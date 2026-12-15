package kube

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

const podList = `{"items": [
  {"metadata": {"name": "app-server-0", "deletionTimestamp": "2026-01-01T00:00:00Z"}, "spec": {"containers": [{"name": "server"}]},
   "status": {"phase": "Running"}},
  {"metadata": {"name": "app-server-b"}, "spec": {"containers": [{"name": "sidecar"}, {"name": "server"}]},
   "status": {"phase": "Running"}},
  {"metadata": {"name": "app-server-a"}, "spec": {"containers": [{"name": "server"}]},
   "status": {"phase": "Running", "containerStatuses": [{"state": {"waiting": {"reason": "CrashLoopBackOff"}}}]}},
  {"metadata": {"name": "app-server-c"}, "spec": {"containers": [{"name": "server"}]},
   "status": {"phase": "Running"}},
  {"metadata": {"name": "app-worker-a"}, "spec": {"containers": [{"name": "worker"}]},
   "status": {"phase": "Pending"}}
]}`

func testScope(runner *processtest.Runner) Scope {
	runner.On("kubectl", "--context", "ctx", "--namespace", "ns", "get", "pods", "-o", "json").
		Returns(podList)

	return Scope{
		Context:   "ctx",
		Namespace: "ns",
		Streams:   process.IO{Stdout: &bytes.Buffer{}},
		Runner:    runner,
	}
}

func serverTarget() Target {
	return Target{
		Name:       "server",
		Containers: []string{"server"},
		MatchPod:   func(name string) bool { return strings.HasPrefix(name, "app-server-") },
	}
}

func TestSelectPodOrdering(t *testing.T) {
	for _, test := range []struct {
		operation string
		index     int
		indexSet  bool
		want      string
	}{
		// app-server-0 is being deleted, so it is never selected.
		{"exec", 0, false, "app-server-b"},
		{"exec", 1, true, "app-server-c"},
		// Unhealthy pods come first for logs without an index so that the
		// failing pod is the default.
		{"logs", 0, false, "app-server-a"},
		{"logs", 2, true, "app-server-a"},
		{"restart", 2, true, "app-server-a"},
	} {
		scope := testScope(&processtest.Runner{})
		pod, err := scope.selectPod(
			context.Background(),
			serverTarget(),
			test.operation,
			test.index,
			test.indexSet,
		)

		if err != nil {
			t.Fatalf("%s %d: %v", test.operation, test.index, err)
		}

		if pod.Metadata.Name != test.want {
			t.Errorf(
				"%s %d selected %s, want %s",
				test.operation,
				test.index,
				pod.Metadata.Name,
				test.want,
			)
		}
	}
}

func TestSelectPodRejectsMissingIndex(t *testing.T) {
	scope := testScope(&processtest.Runner{})
	_, err := scope.selectPod(context.Background(), serverTarget(), "exec", 2, true)

	if err == nil || !strings.Contains(err.Error(), "no Kubernetes pod at index 2") {
		t.Fatalf("error = %v", err)
	}
}

func TestRunCommands(t *testing.T) {
	for _, test := range []struct {
		operation string
		args      []string
		want      string
	}{
		{"restart", nil, "kubectl --context ctx --namespace ns delete pod app-server-b"},
		{"exec", []string{"ls", "-la"}, "kubectl --context ctx --namespace ns exec --stdin app-server-b --container server -- ls -la"},
		{"shell", []string{"1"}, "kubectl --context ctx --namespace ns exec --stdin app-server-c --container server -- /bin/sh"},
		{"forward", []string{"8080:80"}, "kubectl --context ctx --namespace ns port-forward app-server-b 8080:80 --address 127.0.0.1"},
		{"copy-to", []string{"local.txt", "/tmp/remote.txt"}, "kubectl --context ctx --namespace ns cp --retries=5 --container server -- local.txt app-server-b:/tmp/remote.txt"},
	} {
		runner := &processtest.Runner{}
		scope := testScope(runner)
		request, err := ParseOperation(test.operation, test.args)

		if err != nil {
			t.Fatalf("%s: %v", test.operation, err)
		}

		if err := scope.Run(
			context.Background(),
			serverTarget(),
			request,
			"127.0.0.1",
		); err != nil {
			t.Fatalf("%s: %v", test.operation, err)
		}

		lines := runner.Lines()

		if got := lines[len(lines)-1]; got != test.want {
			t.Errorf("%s ran\n  %s\nwant\n  %s", test.operation, got, test.want)
		}
	}
}

func TestLogsDescribesPodFirst(t *testing.T) {
	runner := &processtest.Runner{}
	scope := testScope(runner)
	request, err := ParseOperation("logs", []string{"sidecar"})

	if err != nil {
		t.Fatal(err)
	}

	if err := scope.Run(context.Background(), serverTarget(), request, ""); err != nil {
		t.Fatal(err)
	}

	want := []string{
		"kubectl --context ctx --namespace ns get pods -o json",
		"kubectl --context ctx --namespace ns describe pod app-server-a",
		"kubectl --context ctx --namespace ns logs --follow --tail=100 app-server-a --container sidecar",
	}

	if got := runner.Text(); got != strings.Join(want, "\n") {
		t.Fatalf("commands:\n%s", got)
	}
}

func TestStatusReportsFailedTablesAfterPrintingTheRest(t *testing.T) {
	runner := &processtest.Runner{}
	scope := testScope(runner)

	var out bytes.Buffer

	scope.Streams.Stdout = &out

	runner.On("kubectl", "--context", "ctx", "--namespace", "ns", "get", "cronjobs").
		Fails(1, "forbidden")
	runner.On("kubectl", "--context", "ctx", "--namespace", "ns", "get", "pods").
		Returns("NAME READY\napp-server-b 1/1\nother 1/1\n")
	runner.On("kubectl", "--context", "ctx", "--namespace", "ns", "top", "pod").
		Fails(1, "metrics not available")

	err := scope.Status(context.Background(), StatusOptions{PodMarker: "app-"})

	if err == nil || !strings.Contains(err.Error(), "list Kubernetes cron jobs") {
		t.Fatalf("error = %v", err)
	}

	if strings.Contains(err.Error(), "resource usage") {
		t.Fatalf("optional table failure was reported: %v", err)
	}

	for _, want := range []string{"\nPods\nNAME READY\napp-server-b 1/1\n", "See more info with --all."} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}

	if strings.Contains(out.String(), "other 1/1") {
		t.Errorf("pod marker did not filter rows:\n%s", out.String())
	}
}

func TestHealthyPod(t *testing.T) {
	state := func(text string) kubePod {
		var pod kubePod

		if err := json.Unmarshal(
			[]byte(`{"status": {"phase": "Running", "containerStatuses": [{"state": `+text+`}]}}`),
			&pod,
		); err != nil {
			t.Fatal(err)
		}

		return pod
	}

	for text, want := range map[string]bool{
		`{"running": {}}`: true,
		`{"waiting": {"reason": "CrashLoopBackOff"}}`: false,
		// Between a crash and the wait for the next start.
		`{"terminated": {"exitCode": 1}}`: false,
		// A container that finished its work next to one that runs.
		`{"terminated": {"exitCode": 0}}`: true,
	} {
		if got := state(text).healthy(); got != want {
			t.Errorf("%s: healthy %v, want %v", text, got, want)
		}
	}
}
