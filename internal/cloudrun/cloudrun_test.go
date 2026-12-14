package cloudrun

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/gcloud"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

var ctx = context.Background()

const digest = "europe-docker.pkg.dev/p/r/api@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func serviceJSON(revision string, env map[string]string) string {
	variables := []map[string]string{}

	for name, value := range env {
		variables = append(variables, map[string]string{"name": name, "value": value})
	}

	service := map[string]any{
		"metadata": map[string]any{"generation": 2},
		"spec": map[string]any{
			"template": map[string]any{
				"spec": map[string]any{"containers": []any{map[string]any{"env": variables}}},
			},
			"traffic": []any{map[string]any{"latestRevision": true, "percent": 100}},
		},
		"status": map[string]any{
			"conditions":                []any{map[string]any{"type": "Ready", "status": "True"}},
			"latestReadyRevisionName":   revision,
			"latestCreatedRevisionName": revision,
			"observedGeneration":        2,
			"traffic": []any{
				map[string]any{"revisionName": revision, "percent": 100},
			},
		},
	}
	data, _ := json.Marshal(service)

	return string(data)
}

const revisionJSON = `{"status": {"conditions": [{"type": "Ready", "status": "True"}], "imageDigest": "` + digest + `"}}`

// fakeService answers gcloud like a Cloud Run service that rolls out the
// requested revision suffix and environment.
type fakeService struct {
	mu       sync.Mutex
	revision string
	env      map[string]string
}

func (service *fakeService) install(runner *processtest.Runner) {
	runner.On("gcloud", "run", "services", "describe").Respond = func(process.Command) string {
		service.mu.Lock()
		defer service.mu.Unlock()

		return serviceJSON(service.revision, service.env)
	}
	runner.On("gcloud", "run", "revisions", "describe").Returns(revisionJSON)
	runner.On("gcloud", "run", "services", "update").Respond = func(command process.Command) string {
		service.mu.Lock()
		defer service.mu.Unlock()

		args := command.Arguments
		suffix := args[slices.Index(args, "--revision-suffix")+1]
		name, value, _ := strings.Cut(args[slices.Index(args, "--update-env-vars")+1], "=")
		service.revision = "api-" + suffix
		service.env = map[string]string{name: value}

		return ""
	}
}

func TestRestartRollsOutPinnedImage(t *testing.T) {
	runner := &processtest.Runner{}
	(&fakeService{revision: "api-00001"}).install(runner)

	var out bytes.Buffer

	client := Client{
		Client:  gcloud.Client{Streams: process.IO{Stdout: &out}, Runner: runner},
		Project: "p",
		Region:  "r",
	}

	if err := client.Run(ctx, "restart", []string{"api"}); err != nil {
		t.Fatalf("restart: %v\n%s", err, runner.Text())
	}

	var update string

	for _, line := range runner.Lines() {
		if strings.HasPrefix(line, "gcloud run services update") {
			update = line
		}
	}

	if !strings.Contains(update, "--image "+digest+" --revision-suffix r") ||
		!strings.Contains(update, "--project p --region r") {
		t.Fatalf("update = %s", update)
	}

	if !strings.Contains(out.String(), "Ready: api (api-r") {
		t.Fatalf("output = %s", out.String())
	}
}

func TestRestartRejectsUnpinnedOrSplitServices(t *testing.T) {
	for name, mutate := range map[string]func(map[string]any){
		"split traffic": func(service map[string]any) {
			service["spec"].(map[string]any)["traffic"] = []any{map[string]any{"latestRevision": true, "percent": 50}}
		},
		"stale generation": func(service map[string]any) {
			service["status"].(map[string]any)["observedGeneration"] = 1
		},
		"not ready": func(service map[string]any) {
			service["status"].(map[string]any)["conditions"] = []any{map[string]any{"type": "Ready", "status": "False"}}
		},
	} {
		var service map[string]any

		_ = json.Unmarshal([]byte(serviceJSON("api-00001", nil)), &service)
		mutate(service)
		data, _ := json.Marshal(service)
		runner := &processtest.Runner{}
		runner.On("gcloud", "run", "services", "describe").Returns(string(data))
		runner.On("gcloud", "run", "revisions", "describe").Returns(revisionJSON)
		err := Client{
			Client:  gcloud.Client{Streams: process.IO{Stdout: &bytes.Buffer{}}, Runner: runner},
			Project: "p",
			Region:  "r",
		}.Run(
			ctx,
			"restart",
			[]string{"api"},
		)

		if err == nil || !strings.Contains(err.Error(), "no services updated") {
			t.Errorf("%s: error = %v", name, err)
		}

		if strings.Contains(runner.Text(), "services update") {
			t.Errorf("%s: service was updated", name)
		}
	}
}

func TestRestartStopsWhenServiceChangesMidway(t *testing.T) {
	deployed := strings.Replace(
		serviceJSON("api-00001", nil),
		`"generation":2`,
		`"generation":3`,
		1,
	)
	runner := &processtest.Runner{}
	runner.On("gcloud", "run", "services", "describe").Once().Returns(serviceJSON("api-00001", nil))
	runner.On("gcloud", "run", "services", "describe").Returns(deployed)
	runner.On("gcloud", "run", "revisions", "describe").Returns(revisionJSON)
	err := Client{
		Client:  gcloud.Client{Streams: process.IO{Stdout: &bytes.Buffer{}}, Runner: runner},
		Project: "p",
		Region:  "r",
	}.Run(
		ctx,
		"restart",
		[]string{"api"},
	)

	if err == nil || !strings.Contains(err.Error(), "api changed during restart") {
		t.Fatalf("error = %v", err)
	}

	if strings.Contains(runner.Text(), "services update") {
		t.Fatal("changed service was updated")
	}
}

func TestRestartIgnoresStatusChangesMidway(t *testing.T) {
	runner := &processtest.Runner{}
	(&fakeService{revision: "api-00001"}).install(runner)
	// The status changes between the preflight and the update, as when
	// Cloud Run refreshes the conditions.
	refreshed := strings.Replace(
		serviceJSON("api-00001", nil),
		`"status":"True"`,
		`"status":"True","lastTransitionTime":"now"`,
		1,
	)
	runner.Responses = append(
		[]*processtest.Response{
			(&processtest.Response{Prefix: []string{"gcloud", "run", "services", "describe"}, Stdout: refreshed}).Once(),
		},
		runner.Responses...)

	client := Client{
		Client:  gcloud.Client{Streams: process.IO{Stdout: &bytes.Buffer{}}, Runner: runner},
		Project: "p",
		Region:  "r",
	}

	if err := client.Run(ctx, "restart", []string{"api"}); err != nil {
		t.Fatalf("restart: %v\n%s", err, runner.Text())
	}
}

func TestStatus(t *testing.T) {
	runner := &processtest.Runner{}
	runner.On("gcloud", "run", "services", "describe", "api").Returns(serviceJSON("api-00001", nil))
	runner.On("gcloud", "run", "services", "describe", "worker").Fails(1, "NOT_FOUND")

	var out bytes.Buffer

	err := Client{
		Client:  gcloud.Client{Streams: process.IO{Stdout: &out}, Runner: runner},
		Project: "p",
		Region:  "r",
	}.Run(
		ctx,
		"status",
		[]string{"api", "worker"},
	)

	if err == nil {
		t.Fatal("status ignored a failed service")
	}

	want := "PROJECT: p REGION: r\nSERVICE\tREADY\tREVISION\napi\tTrue\tapi-00001\nworker\terror: NOT_FOUND\t-\n"

	if out.String() != want {
		t.Fatalf("output = %q", out.String())
	}
}

func TestLogsAndShellNeedTheirGcloudComponents(t *testing.T) {
	for _, test := range []struct {
		action, installed, want string
		ran                     bool
	}{
		{"logs", "core\nbeta\nlog-streaming\n", "", true},
		{"logs", "core\nbeta\n", "gcloud components install log-streaming", false},
		{"logs", "core\n", "gcloud components install beta log-streaming", false},
		{"shell", "core\n", "gcloud components install beta", false},
		// An installation from packages lists no components.
		{"logs", "", "", true},
	} {
		runner := &processtest.Runner{}
		runner.On("gcloud", "components", "list").Returns(test.installed)
		runner.On("gcloud", "run", "services", "describe", "api").
			Returns(serviceJSON("api-00001", nil))

		err := Client{
			Client:  gcloud.Client{Streams: process.IO{Stdout: &bytes.Buffer{}}, Runner: runner},
			Project: "p",
			Region:  "r",
		}.Run(ctx, test.action, []string{"api"})

		ran := slices.ContainsFunc(runner.Lines(), func(line string) bool {
			return strings.Contains(line, " beta run services ")
		})

		switch {
		case test.want != "" && (err == nil || !strings.Contains(err.Error(), test.want)):
			t.Errorf("%s with %q: error %v, want %q", test.action, test.installed, err, test.want)
		case test.want != "" && (ran || len(runner.Calls) != 1):
			t.Errorf("%s with %q ran %v", test.action, test.installed, runner.Lines())
		case test.want == "" && test.action == "logs" && (err != nil || !ran):
			t.Errorf(
				"%s with %q: error %v, ran %v",
				test.action,
				test.installed,
				err,
				runner.Lines(),
			)
		}
	}
}
