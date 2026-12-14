package bridge

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/TaitoUnited/taito-go/internal/database"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
	"github.com/TaitoUnited/taito-go/internal/workload"
)

const chatPods = `{"items":[
  {"metadata":{"name":"chat-dev-server-worker-000-xs"},"status":{"phase":"Running"}},
  {"metadata":{"name":"chat-dev-server-555-def"},"status":{"phase":"Failed"},"spec":{"containers":[{"name":"chat-server"}]}},
  {"metadata":{"name":"chat-dev-server-123-abc"},"status":{"phase":"Running"},"spec":{"containers":[{"name":"sidecar"},{"name":"chat-server"}]}}
]}`

// kubeStep is a step of the chat project in its dev namespace, whose pods
// kubectl lists as chatPods.
func kubeStep(
	t *testing.T,
	env map[string]string,
	args ...string,
) (nativeStep, *strings.Builder, *processtest.Runner) {
	t.Helper()

	values := map[string]string{
		"taito_project":      "chat",
		"taito_env":          "dev",
		"taito_target_env":   "dev",
		"taito_version":      "1",
		"taito_containers":   "server server-worker",
		"kubernetes_cluster": "cluster",
		"taito_namespace":    "chat-dev",
		"taito_mode":         "local",
		"taito_command":      "status",
	}

	maps.Copy(values, env)

	step, _, runner := testStep(t, values, args...)

	var output strings.Builder

	step.streams = process.IO{Stdout: &output, Stderr: &output}
	step.state = newChainState()

	runner.On("kubectl", "--context", "chat-dev", "--namespace", "chat-dev", "get", "pods", "-o", "json").
		Returns(chatPods)

	return step, &output, runner
}

// kubectlLines are the kubectl calls other than those that set the context
// and list pods.
func kubectlLines(runner *processtest.Runner) []string {
	return slices.DeleteFunc(runner.Lines(), func(line string) bool {
		return strings.HasPrefix(line, "kubectl config ") ||
			strings.HasSuffix(line, " get pods -o json")
	})
}

func TestKubeRestartDeletesTheReleaseOrTheSelectedPod(t *testing.T) {
	step, _, runner := kubeStep(t, nil)

	if !kubeRestartApplies(step) {
		t.Fatal("restart does not apply without a target")
	}

	if err := kubeWorkload("restart")(step); err != nil {
		t.Fatal(err)
	}

	got := kubectlLines(runner)

	if !slices.Equal(
		got,
		[]string{"kubectl --context chat-dev --namespace chat-dev delete pods -l release=chat-dev"},
	) {
		t.Fatalf("ran %q", got)
	}

	if !strings.Contains(runner.Text(), "kubectl config use-context chat-dev") {
		t.Fatalf("did not set the context: %q", runner.Lines())
	}

	step, _, runner = kubeStep(t, map[string]string{"taito_target": "server"}, "0")

	if err := kubeWorkload("restart")(step); err != nil {
		t.Fatal(err)
	}

	if got := kubectlLines(
		runner,
	); !slices.Equal(
		got,
		[]string{
			"kubectl --context chat-dev --namespace chat-dev delete pod chat-dev-server-123-abc",
		},
	) {
		t.Fatalf("ran %q", got)
	}

	step, _, _ = kubeStep(t, map[string]string{"taito_target": "database"})

	if kubeRestartApplies(step) {
		t.Fatal("restart applies to a database target")
	}
}

func TestKubeExecPreservesTheArguments(t *testing.T) {
	step, _, runner := kubeStep(
		t,
		map[string]string{"taito_target": "server", "TAITO_GO_KUBE_CONTEXT": "chat-dev"},
		"0",
		"printf",
		`literal "quotes" and *`,
	)

	if err := kubeWorkload("exec")(step); err != nil {
		t.Fatal(err)
	}

	last := runner.Calls[len(runner.Calls)-1].Arguments
	want := []string{
		"kubectl",
		"--context",
		"chat-dev",
		"--namespace",
		"chat-dev",
		"exec",
		"--stdin",
		"chat-dev-server-123-abc",
		"--container",
		"chat-server",
		"--",
		"printf",
		`literal "quotes" and *`,
	}

	if !slices.Equal(last, want) || strings.Contains(runner.Text(), "kubectl config") {
		t.Fatalf("ran %q", runner.Lines())
	}
}

func TestKubeLogsPreferAFailedPod(t *testing.T) {
	step, _, runner := kubeStep(t, map[string]string{"taito_target": "server"})

	if err := kubeWorkload("logs")(step); err != nil {
		t.Fatal(err)
	}

	got := kubectlLines(runner)

	if got[len(got)-1] != "kubectl --context chat-dev --namespace chat-dev logs --follow --tail=100 chat-dev-server-555-def --container chat-server" {
		t.Fatalf("ran %q", got)
	}
}

func TestKubeCopyKeepsLiteralPaths(t *testing.T) {
	step, _, runner := kubeStep(
		t,
		map[string]string{"taito_target": "server"},
		"0",
		"literal name*.txt",
		"/var/tmp/remote name.txt",
	)

	if err := kubeWorkload("copy-to")(step); err != nil {
		t.Fatal(err)
	}

	want := []string{
		"kubectl",
		"--context",
		"chat-dev",
		"--namespace",
		"chat-dev",
		"cp",
		"--retries=5",
		"--container",
		"chat-server",
		"--",
		"literal name*.txt",
		"chat-dev-server-123-abc:/var/tmp/remote name.txt",
	}

	if got := runner.Calls[len(runner.Calls)-1].Arguments; !slices.Equal(got, want) {
		t.Fatalf("ran %q", got)
	}

	step, _, runner = kubeStep(
		t,
		map[string]string{"taito_target": "server"},
		"/var/tmp/another file.txt",
		"local target.txt",
	)

	if err := kubeWorkload("copy-from")(step); err != nil {
		t.Fatal(err)
	}

	if got := runner.Calls[len(runner.Calls)-1].Arguments; !slices.Equal(
		got[len(got)-2:],
		[]string{"chat-dev-server-123-abc:/var/tmp/another file.txt", "local target.txt"},
	) {
		t.Fatalf("ran %q", got)
	}
}

func TestKubeForwardBindsLoopbackOrAllInterfacesInDocker(t *testing.T) {
	step, _, runner := kubeStep(t, map[string]string{"taito_target": "server"}, "6000", "6379")

	if err := step.kubeForward(); err != nil {
		t.Fatal(err)
	}

	got := kubectlLines(runner)

	if got[0] != "kubectl --context chat-dev --namespace chat-dev port-forward chat-dev-server-123-abc 6000:6379 --address 127.0.0.1" {
		t.Fatalf("ran %q", got)
	}

	step, _, runner = kubeStep(
		t,
		map[string]string{"taito_target": "server", "taito_docker": "true"},
		"1",
		"6379",
	)
	runner.Responses = nil
	runner.On("kubectl", "--context", "chat-dev", "--namespace", "chat-dev", "get", "pods").
		Returns(`{"items":[
	  {"metadata":{"name":"chat-dev-server-b"},"status":{"phase":"Running"}},
	  {"metadata":{"name":"chat-dev-server-a"},"status":{"phase":"Running"}}]}`)

	if err := step.kubeForward(); err != nil {
		t.Fatal(err)
	}

	if got := kubectlLines(
		runner,
	); got[0] != "kubectl --context chat-dev --namespace chat-dev port-forward chat-dev-server-b 6379:6379 --address 0.0.0.0" {
		t.Fatalf("ran %q", got)
	}
}

func TestParseForwardPorts(t *testing.T) {
	for _, test := range []struct {
		args                 []string
		instance             int
		local, remote, error string
	}{
		{[]string{"6000"}, 0, "6000", "6000", ""},
		{[]string{"6000", "6379"}, 0, "6000", "6379", ""},
		{[]string{"1", "6379"}, 1, "6379", "6379", ""},
		{[]string{"010", "80", "8080"}, 10, "80", "8080", ""},
		{[]string{"x", "80", "8080"}, 0, "", "", "non-negative"},
		{[]string{"80", "70000"}, 0, "", "", "between 1 and 65535"},
		{nil, 0, "", "", "Expected"},
	} {
		instance, local, remote, err := workload.ParseForward(test.args)

		if test.error != "" {
			if err == nil ||
				!strings.Contains(strings.ToLower(err.Error()), strings.ToLower(test.error)) {
				t.Errorf("%q: error %v", test.args, err)
			}

			continue
		}

		if err != nil || instance != test.instance || local != test.local || remote != test.remote {
			t.Errorf("%q: %d %s %s %v", test.args, instance, local, remote, err)
		}
	}
}

func TestKubeStatusShowsTheEnvironmentAcrossNamespaces(t *testing.T) {
	step, output, runner := kubeStep(t, nil, "--all", "--all-namespaces")
	runner.Responses = nil
	runner.On("kubectl", "--context", "chat-dev", "--namespace", "chat-dev", "get", "pods", "-o", "json").
		Returns(`{"items":[
	  {"metadata":{"name":"chat-dev-server-a","namespace":"chat-dev"},
	    "status":{"conditions":[{"type":"PodScheduled","status":"False"}]},
	    "spec":{"containers":[{"image":"server:v2"},{"image":"proxy:v1"},{"image":"proxy:v1"}]}},
	  {"metadata":{"name":"chat-prod-server-a","namespace":"dev"},"spec":{"containers":[{"image":"server:prod"}]}}]}`)

	if err := kubeWorkload("status")(step); err != nil {
		t.Fatal(err)
	}

	text := output.String()

	if !strings.Contains(text, "Pods not ready\nchat-dev/chat-dev-server-a\n") ||
		!strings.Contains(text, "Images\nproxy:v1\nserver:v2\n") ||
		strings.Contains(text, "server:prod") {
		t.Fatalf("output %q", text)
	}

	step, _, _ = kubeStep(t, nil, "--bad")

	if err := kubeWorkload("status")(step); err == nil {
		t.Fatal("accepted an unknown option")
	}
}

func TestKubeDatabaseProxyForwardsToTheWorkloadOrTheProxyInstance(t *testing.T) {
	step, output, runner := kubeStep(t, map[string]string{
		"taito_target":                "server",
		"kubernetes_db_proxy_enabled": "true",
		"database_port":               "6432",
		"database_real_port":          "5432",
		"database_name":               "chat_dev",
	}, "6643")

	if err := step.kubeDatabaseProxy(); err != nil {
		t.Fatal(err)
	}

	got := kubectlLines(runner)

	if got[0] != "kubectl --context chat-dev --namespace chat-dev port-forward chat-dev-server-123-abc 6643:5432 --address 127.0.0.1" {
		t.Fatalf("ran %q", got)
	}

	if want := "Database connection details:\n- host: 127.0.0.1\n- port: 6643\n- database: chat_dev\n\n"; output.String() != want {
		t.Fatalf("output %q", output.String())
	}

	step, _, runner = kubeStep(t, map[string]string{
		"kubernetes_db_proxy_enabled": "true",
		"database_port":               "6432",
		"database_instance":           "chat-db",
		"taito_docker":                "true",
	})
	runner.On("kubectl", "--context", "chat-dev", "--namespace", "db-proxy", "get", "pods").
		Returns(`{"items":[
	  {"metadata":{"name":"other-chat-db-a"},"status":{"phase":"Running"}},
	  {"metadata":{"name":"chat-db-a"},"status":{"phase":"Pending"}},
	  {"metadata":{"name":"chat-db-b"},"status":{"phase":"Running"}}]}`)

	if err := step.kubeDatabaseProxy(); err != nil {
		t.Fatal(err)
	}

	if got := runner.Lines(); got[len(got)-1] != "kubectl --context chat-dev --namespace db-proxy port-forward chat-db-b 6432:5432 --address 0.0.0.0" {
		t.Fatalf("ran %q", got)
	}
}

func TestAroundProxiesStartsTheProxyWithTheRunnerOfTheStep(t *testing.T) {
	fakePortForward(t)

	step, _, _ := kubeStep(t, nil)

	var trace strings.Builder

	step.runner = process.Exec{Trace: &trace}

	if err := step.aroundProxies(
		kubeForwardReady,
		process.New("", "kubectl", "port-forward", "db", "6432:5432"),
	); err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(trace.String(), "+ kubectl port-forward db 6432:5432") {
		t.Fatalf("trace %q", trace.String())
	}
}

// fakePortForward puts a kubectl on PATH whose port-forward runs until it
// is stopped, recording its arguments and the stop in directory.
func fakePortForward(t *testing.T) string {
	t.Helper()
	directory := t.TempDir()
	script := `#!/bin/sh
name=$(echo "$*" | /usr/bin/tr ' :' '__')
echo "$*" >> "$KUBECTL_STATE/calls"
trap 'echo stopped > "$KUBECTL_STATE/$name.stopped"; exit 0' TERM
echo "Forwarding from 127.0.0.1:6432 -> 5432"
while :; do /bin/sleep 0.05; done
`

	if err := os.WriteFile(filepath.Join(directory, "kubectl"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}

	t.Setenv("PATH", directory)
	t.Setenv("KUBECTL_STATE", directory)

	return directory
}

func TestKubeProxyRunsTheRestOfTheChain(t *testing.T) {
	state := fakePortForward(t)
	step, _, _ := kubeStep(t, map[string]string{
		"taito_target": "server", "kubernetes_db_proxy_enabled": "true", "database_port": "6432",
		"taito_command_requires_db_proxy": "true", "taito_command": "db-connect",
	}, "arg")

	if !kubeProxyApplies(step) {
		t.Fatal("the proxy does not apply")
	}

	var nextArgs []string

	step.next = func(args []string) error {
		nextArgs = args

		if active, _ := step.state.lookup(database.ProxyActive); active != "true" {
			t.Error("the proxy is not marked active")
		}

		calls, _ := os.ReadFile(filepath.Join(state, "calls"))

		if !strings.Contains(
			string(calls),
			"port-forward chat-dev-server-123-abc 6432:5432 --address 127.0.0.1",
		) {
			t.Errorf("proxy calls %q", calls)
		}

		return nil
	}

	if err := step.startProjectProxy(); !errors.Is(err, errStopChain) {
		t.Fatalf("err = %v", err)
	}

	stopped, _ := filepath.Glob(filepath.Join(state, "*.stopped"))

	if active, _ := step.state.lookup(
		database.ProxyActive,
	); !slices.Equal(nextArgs, []string{"arg"}) || len(stopped) != 1 ||
		active == "true" {
		t.Fatalf("next %q, stopped %q", nextArgs, stopped)
	}

	step, _, _ = kubeStep(
		t,
		map[string]string{
			"kubernetes_db_proxy_enabled":     "true",
			"taito_command_requires_db_proxy": "true",
			database.ProxyActive:              "true",
		},
	)

	if kubeProxyApplies(step) {
		t.Fatal("started a second proxy")
	}
}

func TestKubeKillDeletesEachPodInTurn(t *testing.T) {
	var slept []time.Duration

	sleepFor = func(_ context.Context, d time.Duration) error {
		slept = append(slept, d)
		return nil
	}

	t.Cleanup(func() { sleepFor = sleepContext })
	step, output, runner := kubeStep(t, map[string]string{"taito_target": "server"})
	runner.On("kubectl", "--context", "chat-dev", "--namespace", "chat-dev", "delete", "pod", "chat-dev-server-123-abc").
		Fails(1, "gone")

	// The other pods are deleted, but the failure is reported.
	if err := step.killPods(); exitCode(err) != 1 {
		t.Fatalf("hid the failure: %v", err)
	}

	want := []string{
		"kubectl --context chat-dev --namespace chat-dev delete pod chat-dev-server-123-abc",
		"kubectl --context chat-dev --namespace chat-dev delete pod chat-dev-server-555-def",
	}

	got := kubectlLines(runner)

	if !slices.Equal(got, want) ||
		!slices.Equal(slept, []time.Duration{30 * time.Second}) ||
		!strings.Contains(output.String(), "sleeping 30 seconds...") {
		t.Fatalf("ran %q, slept %v", got, slept)
	}

	step, _, runner = kubeStep(t, map[string]string{"taito_target": "server"}, "0")

	if err := step.killPods(); err != nil {
		t.Fatal(err)
	}

	if got := kubectlLines(runner); !slices.Equal(got, want[:1]) {
		t.Fatalf("ran %q", got)
	}
}

func TestKubeDownDeletesTheResourcesOfTheEnvironment(t *testing.T) {
	// Neither other projects nor environments that only share the prefix,
	// such as dev-eu and dev2, are touched.
	step, output, runner := kubeStep(t, map[string]string{"taito_environments": "dev dev-eu dev2"})
	runner.On("kubectl", "get", "Service").
		Returns("NAME  TYPE\nchat-dev-server ClusterIP\nother-dev-x ClusterIP\nchat-dev-web ClusterIP\n" +
			"chat-dev-eu-server ClusterIP\nchat-dev2-server ClusterIP\nmychat-dev-server ClusterIP\nx ClusterIP chat-dev-label\nchat-dev ClusterIP\n")
	runner.On("kubectl", "get", "Secret").Returns("chat-dev-db Opaque\n")

	if err := step.deleteProjectResources(); err != nil {
		t.Fatal(err)
	}

	var deletes []string

	for _, line := range runner.Lines() {
		if strings.HasPrefix(line, "kubectl delete") {
			deletes = append(deletes, line)
		}
	}

	want := []string{
		"kubectl delete Service chat-dev-server chat-dev-web chat-dev",
		"kubectl delete Secret chat-dev-db",
	}

	if !slices.Equal(deletes, want) {
		t.Fatalf("deleted %q", deletes)
	}

	if !strings.Contains(runner.Text(), "kubectl config use-context chat-dev") ||
		!strings.Contains(output.String(), "Deleting all Ingresss\nDeleting all Services\n") {
		t.Fatalf("ran %q, output %q", runner.Lines(), output.String())
	}
}

func TestKubeWaitForPodsWaitsAndReportsFailures(t *testing.T) {
	var slept []time.Duration

	sleepFor = func(_ context.Context, d time.Duration) error {
		slept = append(slept, d)
		return nil
	}

	t.Cleanup(func() { sleepFor = sleepContext })

	answers := []string{
		"false <none> chat-dev-server-1 ReplicaSet\n",
		"true <none> chat-dev-server-1 ReplicaSet\nfalse Completed chat-dev-job-1 Job\n",
		"true <none> chat-dev-server-1 ReplicaSet\n",
		"true <none> chat-dev-server-1 ReplicaSet\n",
	}
	step, output, runner := kubeStep(t, nil)
	calls := 0
	runner.On("kubectl", "get", "pods", "-o").Respond = func(process.Command) string {
		calls++
		return answers[min(calls, len(answers))-1]
	}
	runner.On("kubectl", "get", "pods").
		Returns("chat-dev-server-1 1/1 Running\nother-prod-x 1/1 Running\n")

	if err := step.waitForPods(); err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(slept, []time.Duration{3 * time.Second, 2 * time.Second}) ||
		!strings.Contains(output.String(), "Waiting until all containers have been deployed") ||
		strings.Contains(output.String(), "other-prod-x") {
		t.Fatalf("slept %v, output %q", slept, output.String())
	}

	slept = nil
	step, output, runner = kubeStep(t, nil)
	calls = 0
	runner.On("kubectl", "get", "pods", "-o").Respond = func(process.Command) string {
		calls++

		if calls <= 2 {
			return "true <none> chat-dev-server-1 ReplicaSet\n"
		}

		return "false Error chat-dev-server-1 ReplicaSet\n"
	}

	if err := step.waitForPods(); err == nil ||
		!strings.Contains(output.String(), "ERROR: Some of the containers failed to start") ||
		len(slept) != 9 {
		t.Fatalf("err %v, slept %v, output %q", err, slept, output.String())
	}
}

func TestKubeWaitForPodsFailsOnErrorsAndAfterTheTimeout(t *testing.T) {
	var waited time.Duration

	sleepFor = func(_ context.Context, d time.Duration) error {
		waited += d
		return nil
	}

	t.Cleanup(func() { sleepFor = sleepContext })

	// A failure to list the pods does not count as ready.
	step, _, runner := kubeStep(t, nil)
	runner.On("kubectl", "get", "pods", "-o").Fails(1, "Unauthorized")

	if err := step.waitForPods(); err == nil ||
		!strings.Contains(err.Error(), "check the status of the pods") {
		t.Fatalf("kubectl failure: %v", err)
	}

	// A pod that never becomes ready fails the wait after ci_deploy_wait.
	step, output, runner := kubeStep(t, map[string]string{"ci_deploy_wait": "60"})
	runner.On("kubectl", "get", "pods", "-o").Returns("false <none> chat-dev-server-1 ReplicaSet\n")

	if err := step.waitForPods(); exitCode(err) != 1 || waited != time.Minute ||
		!strings.Contains(output.String(), "ERROR: The containers were not ready after 1m0s") {
		t.Fatalf("timeout: %v, waited %v, output %q", err, waited, output.String())
	}
}

func TestKubeTopSortsByUsage(t *testing.T) {
	step, output, runner := kubeStep(t, nil, "mem", "server")
	runner.On("kubectl", "get", "pods", "-o", "wide").
		Returns("chat-dev server-a 1/1 Running\nchat-dev server-b 0/1 Evicted\nchat-dev web-a 1/1 Running\nother server-c 1/1 Running\n")
	runner.On("kubectl", "top", "pods", "--no-headers", "--namespace", "chat-dev").
		Returns("server-a 5m 100Mi\n")
	runner.On("kubectl", "top", "pods", "--no-headers", "--namespace", "other").
		Returns("server-c 9m 300Mi\n")

	if err := step.kubeTop(); err != nil {
		t.Fatal(err)
	}

	want := "This may take a while...\n\n" +
		"server-c                                                     9m     300Mi \n" +
		"server-a                                                     5m     100Mi \n"

	if output.String() != want ||
		!strings.Contains(runner.Text(), "kubectl get pods -o wide --no-headers -A") {
		t.Fatalf("output %q, ran %q", output.String(), runner.Lines())
	}
}

func TestKubeSecretDeleteBacksUpAndDeletesTheConfirmedCertificates(t *testing.T) {
	t.Chdir(t.TempDir())

	var slept []time.Duration

	sleepFor = func(_ context.Context, d time.Duration) error {
		slept = append(slept, d)
		return nil
	}

	t.Cleanup(func() { sleepFor = sleepContext })
	step, output, runner := kubeStep(t, nil, "--all-namespaces")
	runner.On("kubectl", "get", "secret", "--all-namespaces").Returns(
		"NAME NAMESPACE ISSUER ISSUER2\nweb-tls chat-dev letsencrypt-issuer <none>\nother-tls chat-dev selfsigned <none>\n")
	runner.On("kubectl", "get", "secret", "web-tls", "--namespace", "chat-dev", "-o", "yaml").
		Once().
		Returns("kind: Secret\n")
	runner.On("kubectl", "get", "secret", "web-tls").Fails(1, "not found")

	if err := step.deleteCertificateSecrets(); err != nil {
		t.Fatal(err)
	}

	backup, err := os.ReadFile(filepath.Join("tmp", "chat-dev.web-tls"))
	info, _ := os.Stat(filepath.Join("tmp", "chat-dev.web-tls"))

	if err != nil || string(backup) != "kind: Secret\n" || info.Mode().Perm() != 0o600 {
		t.Fatalf("backup %q, %v", backup, err)
	}

	if !strings.Contains(runner.Text(), "kubectl delete secret web-tls --namespace chat-dev") ||
		strings.Contains(runner.Text(), "other-tls") ||
		!strings.Contains(output.String(), "WARNING: Certificate was not renewed automatically") ||
		!slices.Equal(slept, []time.Duration{3 * time.Second}) {
		t.Fatalf("ran %q, output %q", runner.Lines(), output.String())
	}
}

func TestKubeNamespaceSteps(t *testing.T) {
	step, output, runner := kubeStep(t, map[string]string{"taito_command": "env-apply"})

	if err := step.ensureProjectNamespace(); err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(output.String(), "Ensuring Kubernetes namespace exists: chat-dev") ||
		strings.Count(runner.Text(), "kubectl config use-context chat-dev") != 2 {
		t.Fatalf("ran %q, output %q", runner.Lines(), output.String())
	}

	step, output, runner = kubeStep(t, nil)

	if err := step.restartNamespacePods(); err != nil {
		t.Fatal(err)
	}

	lines := runner.Lines()

	if lines[len(lines)-1] != "kubectl delete --all pods --namespace=chat-dev" ||
		!strings.Contains(output.String(), "Restarting pods") {
		t.Fatalf("ran %q", lines)
	}

	step, _, runner = kubeStep(t, nil)
	runner.On("kubectl", "delete", "namespace").Fails(1, "not found")

	if err := step.deleteNamespace(); err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(runner.Text(), "Delete namespace chat-dev from Kubernetes") {
		t.Fatalf("ran %q", runner.Lines())
	}
}

func TestKubeProxyCredentialsAreDeletedAfterCITests(t *testing.T) {
	file := filepath.Join(t.TempDir(), "proxy_credentials.json")

	if err := os.WriteFile(file, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}

	step, _, _ := kubeStep(
		t,
		map[string]string{
			"taito_command":                      "test",
			"taito_mode":                         "ci",
			"taito_proxy_credentials_local_file": file,
		},
	)

	if !proxyCredentialsSaved(step) {
		t.Fatal("the credentials are not deleted")
	}

	if err := step.deleteProxyCredentials(); err != nil || fileExists(file) {
		t.Fatalf("%v, file kept", err)
	}

	if proxyCredentialsSaved(step) {
		t.Fatal("deletes a missing file")
	}
}
