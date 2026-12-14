package bridge

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/TaitoUnited/taito-go/internal/extension"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

func TestSplitLauncherArgsStopsAtTheCommand(t *testing.T) {
	options, command := splitLauncherArgs(
		[]string{"-v", "-o", "acme", "upgrade", "--project", "x", "status", "-v"},
		func(word string) bool { return word == "upgrade" },
	)
	want := []launcherOption{
		{name: "-v"},
		{name: "-o", value: "acme"},
		{name: "upgrade"},
		{name: "--project", value: "x"},
	}

	if !slices.Equal(options, want) || !slices.Equal(command, []string{"status", "-v"}) {
		t.Fatalf("options %v, command %q", options, command)
	}

	if options, command := splitLauncherArgs(
		[]string{"-p"},
		nil,
	); len(options) != 1 ||
		command != nil {
		t.Fatalf("a value option without a value: %v, %q", options, command)
	}
}

func TestKnownTargetMatchesWholeNames(t *testing.T) {
	t.Setenv("taito_containers", "api-v2 web")
	t.Setenv("taito_databases", "database")

	for target, want := range map[string]bool{"root": true, "web": true, "database": true, "api": false, "data": false, "": false} {
		if got := knownTarget(target); got != want {
			t.Errorf("knownTarget(%q) = %v", target, got)
		}
	}
}

func TestProductionLikeMatchesThePrefix(t *testing.T) {
	for env, want := range map[string]bool{"prod": true, "prod-eu": true, "stag": true, "canary": true, "": false, "od": false, "dev": false, "production": false} {
		if got := productionLike(env); got != want {
			t.Errorf("productionLike(%q) = %v", env, got)
		}
	}
}

func TestExportMergeFollowsTheEnvironmentOrder(t *testing.T) {
	t.Setenv("taito_environments", "feat-x dev test stag prod")

	for _, test := range []struct {
		source string
		params []string
		dest   string
		ok     bool
	}{
		{"dev", nil, "test", true},
		{"dev", []string{"prod"}, "master", true},
		{"test", []string{"dev"}, "", false},
		{"master", nil, "", false},
		{"feat-x", nil, "", false},
		{"dev", []string{"-f"}, "", false},
	} {
		t.Setenv("taito_branch", test.source)
		t.Setenv("taito_env_merge_dest", "")

		var output strings.Builder

		run := &runtime{
			ctx:     t.Context(),
			runner:  &processtest.Runner{},
			streams: process.IO{Stdout: &output, Stderr: &output},
			params:  test.params,
		}
		err := run.exportMerge()

		if (err == nil) != test.ok || test.ok && os.Getenv("taito_env_merge_dest") != test.dest {
			t.Errorf(
				"merge from %s %q: %v, destination %q, output %q",
				test.source,
				test.params,
				err,
				os.Getenv("taito_env_merge_dest"),
				output.String(),
			)
		}
	}

	if got := os.Getenv("taito_env_merges"); got != " dev->test  test->stag  stag->master " {
		t.Errorf("merges %q", got)
	}
}

func TestParseSecretSpecs(t *testing.T) {
	secrets, err := parseSecretSpecs(
		"random:db.password db.ssl.ca:copy/other cert:file:shared/ns x:yyyyy:zz mysecret",
		"app",
	)

	if err != nil {
		t.Fatal(err)
	}

	got := make([]string, len(secrets))

	for i, s := range secrets {
		got[i] = s.method + " " + s.name + " " + s.namespace
	}

	// The method is the shorter part.
	want := []string{
		"random db.password app",
		"db.ssl.ca copy other",
		"cert:file shared ns",
		"zz:x yyyyy app",
		"mysecret mysecret app",
	}

	if !slices.Equal(got, want) {
		t.Fatalf("secrets %q", got)
	}

	if _, err := parseSecretSpecs("random:db.password", ""); err == nil {
		t.Fatal("accepted a secret without a namespace")
	}
}

func TestStatusOfKeepsTheExitCode(t *testing.T) {
	if err := statusOf(processtest.ExitError(3)); !errors.Is(err, ExitStatus(3)) {
		t.Fatalf("statusOf = %v", err)
	}

	other := errors.New("other")

	if err := statusOf(other); !errors.Is(err, other) || statusOf(nil) != nil {
		t.Fatalf("statusOf(other) = %v", err)
	}
}

func TestCtrlCAtAConfirmationIsNotADecline(t *testing.T) {
	if err := statusOf(
		errors.Join(process.Interrupted{Signal: syscall.SIGINT}, ExitStatus(130)),
	); !errors.As(
		err,
		new(process.Interrupted),
	) {
		t.Fatalf("statusOf lost the interrupt: %v", err)
	}

	previous := terminalInput
	terminalInput = func(any) bool { return true }

	t.Cleanup(func() { terminalInput = previous })

	step, _, runner := testStep(t, nil)
	runner.On("/bin/bash").Fails(130, "")

	if ok, err := step.confirmDatabaseChange("Delete database", defaultNo); ok || err != nil {
		t.Fatalf("declined: %v, %v", ok, err)
	}

	step, _, runner = testStep(t, nil)
	runner.On("/bin/bash").Interrupts()

	if ok, err := step.confirmDatabaseChange(
		"Delete database",
		defaultNo,
	); ok ||
		!errors.As(err, new(process.Interrupted)) {
		t.Fatalf("interrupted: %v, %v", ok, err)
	}
}

func TestExtensionEntryRejectsMalformedItems(t *testing.T) {
	root := writeExtension(t, acmeManifest, nil)
	manifest, err := readManifest(filepath.Join(root, "acme", "taito-plugin.yaml"))

	if err != nil {
		t.Fatal(err)
	}

	for _, item := range []string{"steps/x", "hooks/", "steps", "hooks/9", "other/0"} {
		if _, err := extensionEntry(manifest, item); err == nil {
			t.Errorf("accepted %q", item)
		}
	}

	if entry, err := extensionEntry(
		manifest,
		"steps/0",
	); err != nil ||
		entry.Step.Name != "vault.show" {
		t.Fatalf("steps/0: %v, %+v", err, entry)
	}
}

func TestWaitForPortStopsWithTheContext(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")

	if err != nil {
		t.Fatal(err)
	}

	port := listener.Addr().(*net.TCPAddr).Port

	if err := waitForPort(t.Context(), &extension.Ready{Port: port}, nil); err != nil {
		t.Fatalf("open port: %v", err)
	}

	_ = listener.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)

	defer cancel()

	if err := waitForPort(
		ctx,
		&extension.Ready{Port: port, Timeout: 30},
		nil,
	); !errors.Is(
		err,
		context.DeadlineExceeded,
	) {
		t.Fatalf("closed port: %v", err)
	}

	interrupted, interrupt := context.WithCancelCause(t.Context())
	interrupt(process.Interrupted{Signal: syscall.SIGINT})

	if err := waitForPort(
		interrupted,
		&extension.Ready{Port: port, Timeout: 30},
		nil,
	); !errors.As(
		err,
		new(process.Interrupted),
	) {
		t.Fatalf("interrupted: %v", err)
	}

	exited := make(chan struct{})
	close(exited)

	if err := waitForPort(
		t.Context(),
		&extension.Ready{Port: port, Timeout: 30},
		exited,
	); !errors.Is(
		err,
		errServiceExited,
	) {
		t.Fatalf("exited service: %v", err)
	}
}

func TestWithSSHAgentOnlyWithoutAnAgent(t *testing.T) {
	command := process.New("", "./local-ci.sh")

	if _, ok := withSSHAgent(func(string) string { return "/agent" }, command); ok {
		t.Fatal("started an agent beside a running one")
	}

	wrapped, ok := withSSHAgent(func(string) string { return "" }, command)

	if ok != fileExistsInPath("ssh-agent") ||
		ok && !strings.HasSuffix(wrapped.Arguments[0], "ssh-agent") {
		t.Fatalf("wrapped %q, %v", wrapped.Arguments, ok)
	}
}

func fileExistsInPath(name string) bool {
	for _, directory := range filepath.SplitList(os.Getenv("PATH")) {
		if executableFile(filepath.Join(directory, name)) {
			return true
		}
	}

	return false
}

func TestEnsureNamespaceCreatesAMissingOne(t *testing.T) {
	step, _, runner := testStep(t, nil)

	if err := step.ensureNamespace("app", true); err != nil || len(runner.Calls) != 1 {
		t.Fatalf("existing: %v, %q", err, runner.Lines())
	}

	step, output, runner := testStep(t, nil)
	runner.On("kubectl", "get", "namespace").Fails(1, "not found")

	if err := step.ensureNamespace("app", true); err != nil {
		t.Fatal(err)
	}

	want := []string{
		"kubectl get namespace app",
		"kubectl create namespace app",
		"kubectl patch serviceaccount default -p 'automountServiceAccountToken: false' --namespace app",
	}

	if !slices.Equal(runner.Lines(), want) ||
		!strings.Contains(output.String(), "Namespace app created") {
		t.Fatalf("ran %q, output %q", runner.Lines(), output.String())
	}

	step, _, runner = testStep(t, nil)
	runner.On("kubectl", "get", "namespace").Fails(1, "not found")
	runner.On("kubectl", "create", "namespace").Fails(1, "forbidden")

	if err := step.ensureNamespace("app", true); err == nil {
		t.Fatal("hid the create error")
	}

	step, _, runner = testStep(t, nil)
	runner.On("kubectl", "get", "namespace").
		Fails(1, "error: You must be logged in to the server (Unauthorized)")

	if err := step.ensureNamespace("app", true); err == nil || len(runner.Calls) != 1 {
		t.Fatalf("took an auth error for a missing namespace: %v, ran %q", err, runner.Lines())
	}
}

func TestRunCIQuotesTheHostScript(t *testing.T) {
	step, _, runner := testStep(t, map[string]string{
		"taito_branch":            "dev",
		"taito_vc_repository_url": "github.com/acme/app",
		"taito_target_env":        "dev",
		"taito_options":           "-c -v",
	}, "tag; rm -rf /")
	step.streams.Stdin = strings.NewReader("y\n")

	if err := step.runCI(); err != nil {
		t.Fatal(err)
	}

	script := runner.Calls[len(runner.Calls)-1].Arguments[4]

	for _, want := range []string{"git clone --single-branch --branch dev git@github.com:acme/app tmp/ci/dev",
		"taito-go -r -c -v ci run continue:dev 'tag; rm -rf /'"} {
		if !strings.Contains(script, want) {
			t.Errorf("missing %q in %q", want, script)
		}
	}
}

func TestDoctlTokenReadsTheYAML(t *testing.T) {
	config := filepath.Join(t.TempDir(), "config.yaml")

	if err := os.WriteFile(
		config,
		[]byte("# access-token: old\naccess-token: secret\ncontext: default\n"),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	if token, err := doctlToken(config); err != nil || token != "secret" {
		t.Fatalf("token %q, %v", token, err)
	}
}

func TestKubeconfigHasUserReadsKUBECONFIG(t *testing.T) {
	config := filepath.Join(t.TempDir(), "config")

	if err := os.WriteFile(
		config,
		[]byte("users:\n  - name: \"clusterUser_acme\"\n    user: {}\n"),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	step, _, _ := testStep(
		t,
		map[string]string{"KUBECONFIG": config + string(filepath.ListSeparator) + "/other"},
	)

	if !step.kubeconfigHasUser("clusteruser_acme") || step.kubeconfigHasUser("other") {
		t.Fatal("did not read the users of KUBECONFIG")
	}
}

func TestGoogleConsoleURLEscapesTheAccount(t *testing.T) {
	got := googleConsoleURL(
		env(map[string]string{"taito_google_authuser": "a+b@example.com"}),
		"sql/instances",
		"acme",
	)

	if got != "https://console.cloud.google.com/sql/instances?authuser=a%2Bb%40example.com&project=acme" {
		t.Fatalf("url %q", got)
	}

	if got := googleConsoleURL(
		func(string) string { return "" },
		"x",
		"p",
	); got != "https://console.cloud.google.com/x?project=p" {
		t.Fatalf("url %q", got)
	}
}

func TestDownloadReportsFailuresAndKeepsTheOldFile(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/config.sh" {
			http.NotFound(w, r)
			return
		}

		_, _ = io.WriteString(w, "taito_x=1\n")
	}))

	defer server.Close()

	destination := filepath.Join(t.TempDir(), "override")

	if err := download(t.Context(), server.URL+"/config.sh", destination); err != nil {
		t.Fatal(err)
	}

	if err := download(
		t.Context(),
		server.URL+"/missing",
		destination,
	); err == nil ||
		!strings.Contains(err.Error(), "404") {
		t.Fatalf("missing: %v", err)
	}

	if data, _ := os.ReadFile(destination); string(data) != "taito_x=1\n" {
		t.Fatalf("saved %q", data)
	}
}
