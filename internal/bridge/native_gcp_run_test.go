package bridge

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

const (
	cloudRunServiceFixture = `{
  "metadata": {"name": "chat-dev-server", "generation": 1},
  "spec": {
    "template": {"spec": {"containers": [{"image": "registry/server:latest"}]}},
    "traffic": [{"latestRevision": true, "percent": 100}]
  },
  "status": {
    "observedGeneration": 1,
    "conditions": [{"type": "Ready", "status": "True"}],
    "latestCreatedRevisionName": "server-00001",
    "latestReadyRevisionName": "server-00001",
    "traffic": [{"revisionName": "server-00001", "percent": 100, "latestRevision": true}]
  }
}`
	cloudRunRevisionFixture = `{
  "metadata": {"annotations": {"run.googleapis.com/execution-environment": "gen2"}},
  "spec": {"containers": [{"image": "registry/server:latest"}]},
  "status": {
    "conditions": [{"type": "Ready", "status": "True"}],
    "imageDigest": "registry/server@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
  }
}`
	cloudRunScope = " --project google-project --region europe-north1"
)

// cloudRunDoc is a decoded gcloud JSON document.
type cloudRunDoc = map[string]any

// fakeCloudRun answers gcloud like the Cloud Run services of a project:
// every service has the same description until it is updated.
type fakeCloudRun struct {
	env      map[string]string
	stdin    io.Reader
	service  cloudRunDoc
	revision cloudRunDoc
	// raw replaces the service descriptions when set.
	raw string
	// fails lists gcloud argument prefixes that fail.
	fails [][]string
	// changed makes the descriptions after the first show a new generation.
	changed bool
	// described changes each service description, given how many times the
	// service was described.
	described func(doc cloudRunDoc, count int)
	// afterUpdate changes the description of an updated service.
	afterUpdate func(cloudRunDoc)

	mu        sync.Mutex
	runner    *processtest.Runner
	updated   map[string]cloudRunDoc
	describes map[string]int
}

func newFakeCloudRun(env map[string]string) *fakeCloudRun {
	values := map[string]string{
		"taito_zone":                "google-project",
		"taito_provider_region":     "europe-north1",
		"taito_project":             "chat",
		"taito_env":                 "dev",
		"taito_target_env":          "dev",
		"taito_containers":          "server worker",
		"taito_commands_only_chain": "go:/gcp-run/services.status",
	}
	maps.Copy(values, env)

	return &fakeCloudRun{
		env:       values,
		service:   cloudRunJSON(cloudRunServiceFixture),
		revision:  cloudRunJSON(cloudRunRevisionFixture),
		updated:   map[string]cloudRunDoc{},
		describes: map[string]int{},
	}
}

func cloudRunJSON(text string) cloudRunDoc {
	var doc cloudRunDoc

	if err := json.Unmarshal([]byte(text), &doc); err != nil {
		panic(err)
	}

	return doc
}

func cloneCloudRun(doc cloudRunDoc) cloudRunDoc {
	data, _ := json.Marshal(doc)
	return cloudRunJSON(string(data))
}

// at returns the value at a dotted path, with numbers indexing lists.
func at(doc any, path string) any {
	for key := range strings.SplitSeq(path, ".") {
		if index, err := strconv.Atoi(key); err == nil {
			doc = doc.([]any)[index]
		} else {
			doc = doc.(cloudRunDoc)[key]
		}
	}

	return doc
}

// put sets the value at a dotted path.
func put(doc cloudRunDoc, path string, value any) {
	dot := strings.LastIndex(path, ".")

	if dot < 0 {
		doc[path] = value
		return
	}

	switch parent := at(doc, path[:dot]).(type) {
	case []any:
		index, _ := strconv.Atoi(path[dot+1:])
		parent[index] = value
	case cloudRunDoc:
		parent[path[dot+1:]] = value
	}
}

// add appends values to the list at a dotted path.
func add(doc cloudRunDoc, path string, values ...any) {
	list, _ := at(doc, path).([]any)
	put(doc, path, append(list, values...))
}

func (fake *fakeCloudRun) install() {
	fake.runner = &processtest.Runner{}

	for _, prefix := range fake.fails {
		fake.runner.On(append([]string{"gcloud"}, prefix...)...).Fails(1, "Permission denied")
	}

	fake.runner.On("gcloud", "run", "services", "describe").Respond = func(command process.Command) string {
		fake.mu.Lock()
		defer fake.mu.Unlock()

		name := command.Arguments[4]
		fake.describes[name]++
		doc, updated := fake.updated[name]

		switch {
		case fake.raw != "":
			return fake.raw
		case fake.changed && fake.describes[name] > 1:
			doc = cloneCloudRun(fake.service)
			put(doc, "metadata.generation", at(doc, "metadata.generation").(float64)+1)
		case !updated:
			doc = fake.service
		}

		if fake.described != nil {
			doc = cloneCloudRun(doc)
			fake.described(doc, fake.describes[name])
		}

		data, _ := json.Marshal(doc)

		return string(data)
	}
	fake.runner.On("gcloud", "run", "revisions", "describe").Respond = func(process.Command) string {
		data, _ := json.Marshal(fake.revision)
		return string(data)
	}
	fake.runner.On("gcloud", "run", "services", "update").Respond = func(command process.Command) string {
		fake.mu.Lock()
		defer fake.mu.Unlock()

		args := command.Arguments
		option := func(name string) string { return args[slices.Index(args, name)+1] }
		name := args[4]
		revision := name + "-" + option("--revision-suffix")
		doc := cloneCloudRun(fake.service)
		put(doc, "status.latestCreatedRevisionName", revision)
		put(doc, "status.latestReadyRevisionName", revision)
		put(doc, "status.traffic.0.revisionName", revision)
		put(doc, "spec.template.spec.containers.0.image", option("--image"))
		put(
			doc,
			"spec.template.spec.containers.0.env",
			[]any{
				cloudRunDoc{
					"name": "TAITO_RESTART_NONCE",
					"value": strings.TrimPrefix(
						option("--update-env-vars"),
						"TAITO_RESTART_NONCE=",
					),
				},
			},
		)

		if fake.afterUpdate != nil {
			fake.afterUpdate(doc)
		}

		fake.updated[name] = doc

		return ""
	}
}

var gcpRunRefs = map[string]string{
	"kill":    gcpRunKill,
	"logs":    "go:/gcp-run/service.logs",
	"restart": "go:/gcp-run/services.restart",
	"shell":   "go:/gcp-run/service.shell",
	"status":  "go:/gcp-run/services.status",
}

// run runs the gcp-run step of command and returns its output. The gcloud
// calls of every run accumulate in the runner.
func (fake *fakeCloudRun) run(t *testing.T, command string, args ...string) (string, error) {
	t.Helper()

	if fake.runner == nil {
		fake.install()
	}

	registered, ok := builtinSteps.Lookup(command, gcpRunRefs[command])

	if !ok {
		t.Fatalf("no gcp-run step for %s", command)
	}

	values := maps.Clone(fake.env)
	values["taito_command"] = command
	step, output, _ := testStep(t, values, args...)
	step.runner = fake.runner
	step.streams.Stdin = stdinOf(fake.stdin)

	if !registered.Applies(step) {
		t.Fatalf("gcp-run %s does not apply", command)
	}

	err := registered.Run(step)

	return output.String(), err
}

func stdinOf(reader io.Reader) io.Reader {
	if reader == nil {
		return strings.NewReader("")
	}

	return reader
}

// calls are the gcloud calls without the program name.
func (fake *fakeCloudRun) calls() []string {
	if fake.runner == nil {
		return nil
	}

	lines := fake.runner.Lines()

	for i, line := range lines {
		lines[i] = strings.TrimPrefix(line, "gcloud ")
	}

	return lines
}

func (fake *fakeCloudRun) count(prefix string) int {
	count := 0

	for _, call := range fake.calls() {
		if strings.HasPrefix(call, prefix) {
			count++
		}
	}

	return count
}

func TestGCPRunStepsReplaceTheHandlerFiles(t *testing.T) {
	handlers := NativeHandlers()

	for _, name := range []string{"kill-40", "logs-40", "restart-40", "shell-40", "status-40"} {
		if !slices.Contains(handlers, "gcp-run/"+name) {
			t.Errorf("gcp-run/%s is not a Go step", name)
		}
	}
}

func TestGCPRunKillNotesRestartAndContinuesWithoutCloudCalls(t *testing.T) {
	for _, test := range []struct {
		env  map[string]string
		args []string
		want string
	}{
		{map[string]string{"taito_target": "server"}, nil, "taito-go restart:server:dev"},
		{map[string]string{"taito_target": "server", "taito_target_env": "pr-123"}, nil, "taito-go restart:server:pr-123"},
		// Kill needs no target, configuration or single runtime.
		{map[string]string{"taito_target": "", "taito_zone": "", "taito_provider_region": "", "taito_project": ""}, []string{"0"},
			"taito-go restart:dev"},
		{map[string]string{"taito_target": "unknown", "taito_commands_only_chain": gcpRunKill + " go:/kubectl/pods.kill"}, nil,
			"taito-go restart:unknown:dev"},
	} {
		fake := newFakeCloudRun(test.env)
		output, err := fake.run(t, "kill", test.args...)

		if err != nil ||
			!strings.Contains(output, "NOTE: Cloud Run service instances cannot be killed.\n") ||
			!strings.Contains(
				output,
				"Use '"+test.want+"' to replace the service revision instead.",
			) ||
			strings.Contains(output, "ERROR") ||
			len(fake.calls()) != 0 {
			t.Errorf("%v: %v\n%s\n%v", test.env, err, output, fake.calls())
		}
	}
}

func TestGCPRunRejectsInvalidSelectionsWithoutCloudCalls(t *testing.T) {
	for _, test := range []struct {
		command string
		env     map[string]string
		args    []string
		want    string
	}{
		{"logs", nil, nil, "ERROR: Select a target: 'taito logs:TARGET:ENV'.\n"},
		{"logs", map[string]string{"taito_target": "unknown"}, nil, "Unknown Cloud Run container"},
		{"logs", map[string]string{"taito_target": "server"}, []string{"0"},
			"ERROR: Cloud Run logs does not support instance indexes; the logs cover every instance."},
		{"logs", map[string]string{"taito_target": "server"}, []string{"--since=1h"}, "ERROR: Cloud Run logs does not accept arguments."},
		{"logs", map[string]string{"taito_target": "server", "taito_commands_only_chain": "go:/gcp-run/service.logs go:/kubectl/pod.logs"}, nil,
			"Enable only one runtime plugin per environment."},
		{"shell", nil, nil, "ERROR: Select a target: 'taito shell:TARGET:ENV'."},
		{"shell", map[string]string{"taito_target": "unknown"}, nil, "Unknown Cloud Run container"},
		{"shell", map[string]string{"taito_target": "server"}, []string{"0"}, "does not support instance indexes; Cloud Run selects the instance."},
		{"shell", map[string]string{"taito_target": "server"}, []string{"bash"}, "ERROR: Cloud Run shell does not accept arguments."},
		{"restart", map[string]string{"taito_target": "nightly", "taito_jobs": "nightly"}, nil, "Unknown Cloud Run container 'nightly'."},
		{"restart", map[string]string{"taito_target": "serve"}, nil, "Unknown Cloud Run container 'serve'."},
		{"restart", map[string]string{"taito_target": "mailer", "taito_functions": "mailer"}, nil,
			"ERROR: Target 'mailer' is a function; Cloud Run commands support containers only."},
		{"logs", map[string]string{"taito_target": "client", "taito_static_contents": "client"}, nil,
			"ERROR: Target 'client' is a static content; Cloud Run commands support containers only."},
		{"restart", map[string]string{"taito_containers": ""}, nil, "No Cloud Run containers configured."},
		{"restart", nil, []string{"0"}, "ERROR: Cloud Run restart does not support instance indexes; it replaces every instance."},
		{"restart", nil, []string{"--force"}, "ERROR: Cloud Run restart does not accept arguments."},
		{"restart", map[string]string{"taito_commands_only_chain": "go:/kubectl/pods.restart"}, nil, "only one runtime plugin"},
		{"status", map[string]string{"taito_target": "serve"}, nil, "Unknown Cloud Run container"},
		{"status", map[string]string{"taito_containers": ""}, nil, "No Cloud Run containers configured."},
		{"status", map[string]string{"taito_commands_only_chain": "go:/gcp-run/services.status go:/kubectl/kubernetes.status"}, nil,
			"only one runtime plugin"},
		{"status", map[string]string{"taito_commands_only_chain": "go:/gcp-run/services.status go:/docker-compose/containers.status"}, nil,
			"only one runtime plugin"},
		{"status", nil, []string{"--all-namespaces"}, "Cloud Run status does not accept arguments."},
		{"status", nil, []string{"0"}, "Cloud Run status does not accept arguments."},
		{"status", map[string]string{"taito_zone": ""}, nil, "taito_zone: parameter null or not set"},
	} {
		fake := newFakeCloudRun(test.env)
		output, err := fake.run(t, test.command, test.args...)

		if exitCode(err) != 1 || !strings.Contains(output, test.want) || len(fake.calls()) != 0 {
			t.Errorf(
				"%s %v %q: %v\n%s\n%v",
				test.command,
				test.env,
				test.args,
				err,
				output,
				fake.calls(),
			)
		}
	}
}

func TestGCPRunRuntimeConflictsCountOnlyBuiltinStepsThatApply(t *testing.T) {
	for name, env := range map[string]map[string]string{
		// Handler files and extension steps are not runtime plugins, whatever
		// their directory is named.
		"extension directory": {"taito_target": "server",
			"taito_commands_only_chain": "go:/gcp-run/service.logs /project/extensions/kubectl/logs-50 /plugins/docker-compose/logs-50"},
		// The kubectl logs step skips targets that are not containers.
		"skipped step": {"taito_target": "api", "gcp_run_service_api": "api-service",
			"taito_commands_only_chain": "go:/gcp-run/service.logs go:/kubectl/pod.logs"},
	} {
		fake := newFakeCloudRun(env)

		if output, err := fake.run(
			t,
			"logs",
		); err != nil ||
			fake.count("beta run services logs tail ") != 1 {
			t.Errorf("%s: %v\n%s", name, err, output)
		}
	}
}

func TestGCPRunServiceNamesFollowTheTargetSetting(t *testing.T) {
	fake := newFakeCloudRun(
		map[string]string{
			"gcp_run_service_admin_ui": "admin",
			"taito_containers":         "server admin-ui",
		},
	)

	if _, err := fake.run(
		t,
		"status",
	); err != nil ||
		fake.count("run services describe admin ") != 1 ||
		fake.count("run services describe chat-dev-server ") != 1 {
		t.Fatalf("status: %v %q", err, fake.calls())
	}

	// A target with a service setting is a Cloud Run container.
	fake = newFakeCloudRun(
		map[string]string{"taito_target": "api", "gcp_run_service_api": "api-service"},
	)

	if _, err := fake.run(
		t,
		"logs",
	); err != nil ||
		fake.count("beta run services logs tail api-service ") != 1 {
		t.Fatalf("logs: %v %q", err, fake.calls())
	}
}

func TestGCPRunLogsFollowsOnlyTheSelectedService(t *testing.T) {
	fake := newFakeCloudRun(map[string]string{"taito_target": "server"})
	output, err := fake.run(t, "logs")
	want := []string{
		"components list --only-local-state '--format=value(id)'",
		"run services describe chat-dev-server" + cloudRunScope + " --format=json",
		"beta run services logs tail chat-dev-server" + cloudRunScope,
	}

	if err != nil || !slices.Equal(fake.calls(), want) ||
		!strings.Contains(
			output,
			"PROJECT: google-project REGION: europe-north1 SERVICE: chat-dev-server",
		) {
		t.Fatalf("%v\n%s\n%q", err, output, fake.calls())
	}

	fake = newFakeCloudRun(
		map[string]string{"taito_target": "server", "taito_target_env": "pr-123"},
	)

	if _, err := fake.run(
		t,
		"logs",
	); err != nil ||
		fake.count("beta run services logs tail chat-pr-123-server ") != 1 {
		t.Fatalf("PR logs: %v %q", err, fake.calls())
	}
}

func TestGCPRunLogsFailures(t *testing.T) {
	fake := newFakeCloudRun(map[string]string{"taito_target": "server"})
	fake.fails = [][]string{{"run", "services", "describe"}}
	output, err := fake.run(t, "logs")

	if exitCode(err) != 1 || fake.count("beta run services logs") != 0 ||
		!strings.Contains(
			output,
			"ERROR: Could not describe Cloud Run service 'chat-dev-server'",
		) ||
		!strings.Contains(output, "Permission denied") {
		t.Fatalf("describe failure: %v\n%s", err, output)
	}

	// A failed stream keeps its status; gcloud printed the diagnostics.
	fake = newFakeCloudRun(map[string]string{"taito_target": "server"})
	fake.fails = [][]string{{"beta", "run", "services", "logs", "tail"}}
	output, err = fake.run(t, "logs")

	if exitCode(err) != 1 || strings.Contains(output, "ERROR") {
		t.Fatalf("stream failure: %v\n%s", err, output)
	}
}

func TestGCPRunRestartPinsTheDeployedDigestAndVerifiesTheReplacement(t *testing.T) {
	fake := newFakeCloudRun(map[string]string{"taito_target": "server"})
	output, err := fake.run(t, "restart")

	if err != nil || !strings.Contains(output, "Ready: chat-dev-server (chat-dev-server-r") {
		t.Fatalf("%v\n%s", err, output)
	}

	calls := fake.calls()
	update := calls[slices.IndexFunc(calls, func(call string) bool { return strings.HasPrefix(call, "run services update") })]

	if !strings.HasPrefix(update, "run services update chat-dev-server"+cloudRunScope+
		" --image registry/server@sha256:"+strings.Repeat("a", 64)+" --revision-suffix r") ||
		!strings.Contains(update, " --update-env-vars TAITO_RESTART_NONCE=") ||
		fake.count(
			"run services describe ",
		) != 3 || fake.count("run revisions describe ") != 2 || len(calls) != 6 {
		t.Fatalf("calls %q", calls)
	}

	// Immediate restarts have different nonces.
	if _, err := fake.run(t, "restart"); err != nil {
		t.Fatal(err)
	}

	nonces := map[string]bool{}

	for _, call := range fake.calls() {
		if _, nonce, ok := strings.Cut(call, "TAITO_RESTART_NONCE="); ok {
			nonces[nonce] = true
		}
	}

	if len(nonces) != 2 {
		t.Fatalf("nonces %v", nonces)
	}
}

func TestGCPRunRestartsEveryConfiguredServiceOfTheEnvironment(t *testing.T) {
	fake := newFakeCloudRun(map[string]string{"taito_target_env": "pr-123"})
	output, err := fake.run(t, "restart")

	if err != nil || !strings.Contains(output, "Ready: chat-pr-123-server") ||
		!strings.Contains(output, "Ready: chat-pr-123-worker") ||
		fake.count("run services update ") != 2 {
		t.Fatalf("%v\n%s", err, output)
	}
}

func TestGCPRunRestartPreflightsEveryServiceBeforeUpdates(t *testing.T) {
	split := func(doc cloudRunDoc) { add(doc, "spec.traffic", cloudRunDoc{"revisionName": "older", "percent": 10}) }

	for name, setup := range map[string]func(*fakeCloudRun){
		"one invalid service": func(fake *fakeCloudRun) {
			worker := cloneCloudRun(fake.service)
			put(worker, "spec.traffic.0.latestRevision", false)
			fake.updated["chat-dev-worker"] = worker
		},
		"split traffic": func(fake *fakeCloudRun) { split(fake.service) },
		"pinned revision": func(fake *fakeCloudRun) {
			put(fake.service, "spec.traffic.0", cloudRunDoc{"revisionName": "server-00001", "percent": 100})
		},
		"tagged traffic": func(fake *fakeCloudRun) { put(fake.service, "spec.traffic.0.tag", "preview") },
		"tagged serving revision": func(fake *fakeCloudRun) {
			add(fake.service, "status.traffic", cloudRunDoc{"tag": "preview", "revisionName": "older", "percent": 0})
		},
		"sidecar": func(fake *fakeCloudRun) {
			add(fake.service, "spec.template.spec.containers", cloudRunDoc{"image": "sidecar:latest"})
		},
		"not ready":        func(fake *fakeCloudRun) { put(fake.service, "status.conditions.0.status", "False") },
		"pending revision": func(fake *fakeCloudRun) { put(fake.service, "status.latestCreatedRevisionName", "pending") },
		"stale generation": func(fake *fakeCloudRun) { put(fake.service, "status.observedGeneration", 0) },
		"nonce from secret": func(fake *fakeCloudRun) {
			put(fake.service, "spec.template.spec.containers.0.env",
				[]any{cloudRunDoc{"name": "TAITO_RESTART_NONCE", "valueFrom": cloudRunDoc{"secretKeyRef": cloudRunDoc{"name": "secret"}}}})
		},
		"missing service":     func(fake *fakeCloudRun) { fake.fails = [][]string{{"run", "services", "describe"}} },
		"revision denied":     func(fake *fakeCloudRun) { fake.fails = [][]string{{"run", "revisions", "describe"}} },
		"unpinned image":      func(fake *fakeCloudRun) { put(fake.revision, "status.imageDigest", "registry/server:latest") },
		"unready revision":    func(fake *fakeCloudRun) { put(fake.revision, "status.conditions.0.status", "False") },
		"concurrent rollout":  func(fake *fakeCloudRun) { fake.changed = true; fake.env["taito_target"] = "server" },
		"malformed responses": func(fake *fakeCloudRun) { fake.raw = "invalid" },
	} {
		fake := newFakeCloudRun(nil)
		setup(fake)
		output, err := fake.run(t, "restart")

		if exitCode(err) != 1 || fake.count("run services update ") != 0 ||
			!strings.Contains(output, "ERROR: ") {
			t.Errorf("%s: %v\n%s\n%q", name, err, output, fake.calls())
		}
	}

	fake := newFakeCloudRun(nil)
	fake.updated["chat-dev-worker"] = cloneCloudRun(fake.service)
	put(fake.updated["chat-dev-worker"], "spec.traffic.0.latestRevision", false)
	output, _ := fake.run(t, "restart")

	if !strings.Contains(output, "chat-dev-worker: restart preflight failed; no services updated") {
		t.Errorf("preflight output:\n%s", output)
	}

	fake = newFakeCloudRun(map[string]string{"taito_target": "server"})
	fake.changed = true

	if output, _ := fake.run(
		t,
		"restart",
	); !strings.Contains(
		output,
		"chat-dev-server changed during restart",
	) {
		t.Errorf("concurrent output:\n%s", output)
	}
}

func TestGCPRunRestartReportsCompletedFailedAndUnattemptedServices(t *testing.T) {
	fake := newFakeCloudRun(map[string]string{"taito_containers": "server worker mailer"})
	fake.fails = [][]string{{"run", "services", "update", "chat-dev-worker"}}
	output, err := fake.run(t, "restart")

	if exitCode(err) != 1 || !strings.Contains(output, "Completed: chat-dev-server\n") ||
		!strings.Contains(output, "Failed: chat-dev-worker (replacement chat-dev-worker-r") ||
		!strings.Contains(
			output,
			"Unattempted: chat-dev-mailer",
		) || fake.count("run services update ") != 2 {
		t.Fatalf("%v\n%s", err, output)
	}
}

func TestGCPRunRestartVerifiesReadinessAndTrafficBeforeSuccess(t *testing.T) {
	for _, change := range []func(cloudRunDoc){
		func(doc cloudRunDoc) { put(doc, "status.conditions.0.status", "False") },
		func(doc cloudRunDoc) { put(doc, "status.traffic.0.revisionName", "older") },
		func(doc cloudRunDoc) { put(doc, "status.latestReadyRevisionName", "older") },
		func(doc cloudRunDoc) { put(doc, "spec.template.spec.containers.0.env", []any{}) },
	} {
		fake := newFakeCloudRun(map[string]string{"taito_target": "server"})
		fake.afterUpdate = change
		output, err := fake.run(t, "restart")

		if exitCode(err) != 1 || !strings.Contains(output, "Failed: chat-dev-server") ||
			strings.Contains(output, "Ready: chat-dev-server") {
			t.Errorf("%v\n%s", err, output)
		}
	}
}

// streamRunner records the standard input of the commands it runs.
type streamRunner struct {
	*processtest.Runner

	input []string
}

func (runner *streamRunner) Run(
	ctx context.Context,
	command process.Command,
	streams process.IO,
) error {
	if streams.Stdin != nil {
		data, _ := io.ReadAll(streams.Stdin)
		runner.input = append(runner.input, string(data))
	}

	return runner.Runner.Run(ctx, command, streams)
}

func sshEnabled(env map[string]string) *fakeCloudRun {
	fake := newFakeCloudRun(map[string]string{"taito_target": "server"})
	maps.Copy(fake.env, env)
	put(fake.service, "metadata.annotations", cloudRunDoc{"run.googleapis.com/ssh-enabled": "true"})

	return fake
}

func TestGCPRunShellConnectsToTheServingRevision(t *testing.T) {
	fake := sshEnabled(nil)
	output, err := fake.run(t, "shell")
	want := []string{
		"components list --only-local-state '--format=value(id)'",
		"run services describe chat-dev-server" + cloudRunScope + " --format=json",
		"run revisions describe server-00001" + cloudRunScope + " --format=json",
		"beta run services ssh chat-dev-server" + cloudRunScope + " --revision server-00001",
	}

	if err != nil || !slices.Equal(fake.calls(), want) ||
		!strings.Contains(
			output,
			"PROJECT: google-project REGION: europe-north1 SERVICE: chat-dev-server",
		) {
		t.Fatalf("%v\n%s\n%q", err, output, fake.calls())
	}

	fake = sshEnabled(map[string]string{"taito_target_env": "pr-123"})

	if _, err := fake.run(
		t,
		"shell",
	); err != nil ||
		fake.count("beta run services ssh chat-pr-123-server ") != 1 {
		t.Fatalf("PR shell: %v %q", err, fake.calls())
	}

	// The serving revision can enable SSH without the service annotation.
	fake = newFakeCloudRun(map[string]string{"taito_target": "server"})
	at(fake.revision, "metadata.annotations").(cloudRunDoc)["run.googleapis.com/ssh-enabled"] = "true"

	if _, err := fake.run(t, "shell"); err != nil || fake.count("beta run services ssh ") != 1 {
		t.Fatalf("revision annotation: %v %q", err, fake.calls())
	}

	// A newer template with a sidecar does not matter; the serving revision does.
	fake = sshEnabled(nil)
	put(fake.service, "status.latestCreatedRevisionName", "server-00002")
	add(fake.service, "spec.template.spec.containers", cloudRunDoc{"image": "sidecar"})

	if _, err := fake.run(
		t,
		"shell",
	); err != nil ||
		fake.count(
			"beta run services ssh chat-dev-server"+cloudRunScope+" --revision server-00001",
		) != 1 {
		t.Fatalf("sidecar template: %v %q", err, fake.calls())
	}
}

func TestGCPRunShellPassesTheTerminalAndKeepsTheStatus(t *testing.T) {
	fake := sshEnabled(nil)
	fake.stdin = strings.NewReader("shell input\n")
	fake.install()

	runner := &streamRunner{Runner: fake.runner}
	registered, _ := builtinSteps.Lookup("shell", gcpRunRefs["shell"])
	step, _, _ := testStep(t, fake.env)
	step.runner, step.streams.Stdin = runner, fake.stdin

	if err := registered.Run(step); err != nil || !slices.Contains(runner.input, "shell input\n") {
		t.Fatalf("%v %q", err, runner.input)
	}

	for _, code := range []int{1, 130} {
		fake := sshEnabled(nil)
		fake.install()
		fake.runner.Responses = append(
			[]*processtest.Response{
				{Prefix: []string{"gcloud", "beta", "run", "services", "ssh"}, ExitCode: code},
			},
			fake.runner.Responses...)
		output, err := fake.run(t, "shell")

		if exitCode(err) != code || strings.Contains(output, "ERROR") {
			t.Errorf("exit %d: %v\n%s", code, err, output)
		}
	}
}

func TestGCPRunShellRejectsUnsupportedServices(t *testing.T) {
	for name, test := range map[string]struct {
		setup func(*fakeCloudRun)
		want  string
	}{
		"missing service": {func(fake *fakeCloudRun) { fake.fails = [][]string{{"run", "services", "describe"}} }, "ERROR: Could not describe"},
		"revision denied": {func(fake *fakeCloudRun) { fake.fails = [][]string{{"run", "revisions", "describe"}} },
			"ERROR: Describe Cloud Run revision server-00001: gcloud: exit status 1: Permission denied.\n"},
		"ssh disabled": {func(fake *fakeCloudRun) { put(fake.service, "metadata.annotations", cloudRunDoc{}) },
			"ERROR: chat-dev-server: enable Cloud Run SSH on the service before connecting " +
				"(annotation run.googleapis.com/ssh-enabled=true, usually set in Terraform).\n"},
		"ssh disabled on the revision": {func(fake *fakeCloudRun) {
			at(fake.revision, "metadata.annotations").(cloudRunDoc)["run.googleapis.com/ssh-enabled"] = "false"
		}, "enable Cloud Run SSH on the service before connecting"},
		"split traffic": {func(fake *fakeCloudRun) {
			add(fake.service, "status.traffic", cloudRunDoc{"revisionName": "other", "percent": 10})
		}, "shell requires one serving revision"},
		"no traffic": {func(fake *fakeCloudRun) { put(fake.service, "status.traffic", []any{}) }, "shell requires one serving revision"},
		"first generation": {func(fake *fakeCloudRun) {
			put(fake.revision, "metadata.annotations", cloudRunDoc{"run.googleapis.com/execution-environment": "gen1"})
		}, "server-00001: shell requires a second-generation, single-container revision"},
		"sidecar revision": {func(fake *fakeCloudRun) { add(fake.revision, "spec.containers", cloudRunDoc{"image": "sidecar"}) },
			"server-00001: shell requires a second-generation, single-container revision"},
	} {
		fake := sshEnabled(nil)
		test.setup(fake)
		output, err := fake.run(t, "shell")

		if exitCode(err) != 1 || fake.count("beta run services ssh") != 0 ||
			!strings.Contains(output, "ERROR: ") ||
			!strings.Contains(output, test.want) {
			t.Errorf("%s: %v\n%s\n%q", name, err, output, fake.calls())
		}
	}
}

func TestGCPRunStatusDescribesTheConfiguredServices(t *testing.T) {
	fake := newFakeCloudRun(nil)
	output, err := fake.run(t, "status")
	calls := fake.calls()
	// The services are described concurrently.
	slices.Sort(calls)

	status := "PROJECT: google-project REGION: europe-north1\nSERVICE\tREADY\tREVISION\n" +
		"chat-dev-server\tTrue\tserver-00001\nchat-dev-worker\tTrue\tserver-00001\n"

	if err != nil || !strings.Contains(output, status) || !slices.Equal(calls, []string{
		"run services describe chat-dev-server" + cloudRunScope + " --format=json",
		"run services describe chat-dev-worker" + cloudRunScope + " --format=json",
	}) {
		t.Fatalf("%v\n%s\n%q", err, output, calls)
	}

	fake = newFakeCloudRun(
		map[string]string{"taito_target": "server", "taito_target_env": "pr-123"},
	)
	put(fake.service, "status.conditions.0.status", "False")
	output, err = fake.run(t, "status")

	if err != nil || !strings.Contains(output, "chat-pr-123-server\tFalse\tserver-00001") ||
		len(fake.calls()) != 1 {
		t.Fatalf("PR target: %v\n%s", err, output)
	}
}

func TestGCPRunStatusFailsOnMissingServicesAndMalformedResponses(t *testing.T) {
	fake := newFakeCloudRun(map[string]string{"taito_containers": "server worker mailer"})
	fake.fails = [][]string{{"run", "services", "describe", "chat-dev-worker"}}
	output, err := fake.run(t, "status")

	// Every service has a row, in order, before the error.
	if exitCode(err) != 1 ||
		!strings.Contains(output, "SERVICE\tREADY\tREVISION\nchat-dev-server\tTrue\tserver-00001\n"+
			"chat-dev-worker\terror: Permission denied\t-\nchat-dev-mailer\tTrue\tserver-00001\nERROR: Could not read status") ||
		!strings.Contains(output, "describe Cloud Run service 'chat-dev-worker'") {
		t.Fatalf("%v\n%s", err, output)
	}

	fake = newFakeCloudRun(nil)
	fake.raw = "invalid"

	if output, err := fake.run(
		t,
		"status",
	); exitCode(err) != 1 ||
		!strings.Contains(output, "chat-dev-server\terror: invalid Cloud Run response") ||
		!strings.Contains(output, "chat-dev-worker\terror: invalid Cloud Run response") {
		t.Fatalf("malformed: %v\n%s", err, output)
	}
}

func TestGCPRunRestartHintsAtStatusForUnsupportedServices(t *testing.T) {
	fake := newFakeCloudRun(
		map[string]string{"taito_target": "server", "taito_target_env": "pr-123"},
	)
	put(fake.service, "spec.traffic.0.tag", "preview")
	output, err := fake.run(t, "restart")

	if exitCode(err) != 1 ||
		!strings.Contains(
			output,
			"ERROR: chat-pr-123-server: restart preflight failed; no services updated: "+
				"chat-pr-123-server: restart requires a ready single-container service with 100% untagged traffic following latest.\n"+
				"Check 'taito-go status:pr-123' and Cloud Run traffic settings.\n",
		) {
		t.Fatalf("%v\n%s", err, output)
	}

	// Other preflight failures have no hint.
	fake = newFakeCloudRun(map[string]string{"taito_target": "server"})
	fake.fails = [][]string{{"run", "revisions", "describe"}}

	if output, _ := fake.run(t, "restart"); strings.Contains(output, "Check 'taito-go status") {
		t.Fatalf("revision failure:\n%s", output)
	}
}

func TestGCPRunRestartIgnoresStatusChangesDuringTheRestart(t *testing.T) {
	fake := newFakeCloudRun(map[string]string{"taito_target": "server"})
	fake.described = func(doc cloudRunDoc, count int) {
		put(doc, "status.conditions.0.lastTransitionTime", strconv.Itoa(count))
	}
	output, err := fake.run(t, "restart")

	if err != nil || !strings.Contains(output, "Ready: chat-dev-server") ||
		fake.count("run services update ") != 1 {
		t.Fatalf("%v\n%s", err, output)
	}
}

func TestSentenceFormatsCloudRunErrors(t *testing.T) {
	for message, want := range map[string]string{
		"could not describe it":            "Could not describe it.",
		"chat-dev-server: restart failed":  "chat-dev-server: restart failed.",
		"done.":                            "Done.",
		"could not restart:\nCompleted: a": "Could not restart:\nCompleted: a",
	} {
		if got := sentence(message); got != want {
			t.Errorf("sentence(%q) = %q, want %q", message, got, want)
		}
	}
}
