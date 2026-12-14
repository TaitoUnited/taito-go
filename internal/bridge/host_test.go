package bridge

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

func TestHostOptionsEndAtTheCommand(t *testing.T) {
	t.Setenv("taito_mode", "")

	launch := &host{}
	launch.parseOptions(
		[]string{"-q", "-m", "/a b:/c", "-c", "--arm64", "-x", "status:dev", "-c", "--", "-q"},
	)

	if launch.mode != "normal" || !launch.quiet || !launch.continueFlag ||
		launch.platform != "linux/arm64/v8" ||
		!slices.Equal(launch.userMounts, []string{"/a b:/c"}) ||
		!slices.Equal(launch.options, []string{"-q", "-x"}) ||
		!slices.Equal(launch.args, []string{"status:dev", "-c", "--", "-q"}) {
		t.Fatalf("launch = %+v", launch)
	}

	launch = &host{}
	launch.parseOptions([]string{"-d", "autocomplete", "--", "ls", "-la"})

	if launch.mode != "autocomplete" || !launch.shellCommand ||
		!slices.Equal(launch.options, []string{"--"}) ||
		!slices.Equal(launch.args, []string{"ls", "-la"}) {
		t.Fatalf("launch = %+v", launch)
	}
}

func TestHostRefusesPlanAfterTheCommand(t *testing.T) {
	t.Setenv("taito_mode", "")
	t.Setenv("taito_organization_param", "")

	var stderr bytes.Buffer

	runner := &processtest.Runner{}
	launch := &host{runner: runner, streams: process.IO{Stderr: &stderr}}

	var status ExitStatus

	if err := launch.main(
		[]string{"env", "apply:dev", "--plan"},
	); !errors.As(err, &status) || status != 2 ||
		!strings.Contains(stderr.String(), "taito-go --plan env apply:dev") ||
		len(runner.Calls) > 0 {
		t.Fatalf("%v, %q, ran %q", err, stderr.String(), runner.Text())
	}
}

func TestForwardLocalPort(t *testing.T) {
	for _, test := range []struct {
		args       []string
		want, fail string
	}{
		{[]string{"6600"}, "6600", ""},
		{[]string{"6600", "6379"}, "6600", ""},
		{[]string{"1", "6600"}, "6600", ""},
		{[]string{"2", "6600", "6379"}, "6600", ""},
		{[]string{"x", "6600", "6379"}, "", "non-negative index"},
		{nil, "", "Expected forward"},
		{[]string{"70000"}, "", "between 1 and 65535"},
		{[]string{"6600", "0"}, "", "between 1 and 65535"},
	} {
		got, problem := forwardLocalPort(test.args)

		if got != test.want || test.fail == "" && problem != "" ||
			test.fail != "" && !strings.Contains(problem, test.fail) {
			t.Errorf("forwardLocalPort(%q) = %q, %q", test.args, got, problem)
		}
	}
}

func TestExtensionsMountLocalDirectories(t *testing.T) {
	t.Setenv("taito_home_path", "/home/user")
	t.Setenv("taito_project_path", "/work/project")
	t.Setenv("taito_extensions", "./ext ~/shared git@github.com:org/repo.git/folder")
	t.Setenv("taito_global_extensions", "ext=https://example.invalid/ext.tar.gz")

	launch := &host{container: container{containerHome: "/home/taito"}}
	launch.readExtensions()

	if want := "/work/project/ext;/home/taito/shared;/home/taito/.taito/extensions/repo/folder;" +
		"/home/taito/.taito/extensions/ext"; launch.extensionPaths != want {
		t.Fatalf("paths = %q", launch.extensionPaths)
	}

	want := []string{
		"/work/project/ext:/work/project/ext",
		"/home/user/shared:/home/taito/shared",
	}

	if !slices.Equal(launch.extensionMounts, want) {
		t.Fatalf("mounts = %q", launch.extensionMounts)
	}

	want = []string{
		"/work/project/ext",
		"/home/user/shared",
		"/home/user/.taito/extensions/repo/folder",
		"/home/user/.taito/extensions/ext",
	}

	if !slices.Equal(launch.extensionDirs, want) {
		t.Fatalf("directories = %q", launch.extensionDirs)
	}
}

// TestMissingDownloadedExtensionIsHarmless checks that a git extension
// that is not downloaded only adds a root without plugins.
func TestMissingDownloadedExtensionIsHarmless(t *testing.T) {
	builtin := t.TempDir()

	if err := os.MkdirAll(filepath.Join(builtin, "basic"), 0o755); err != nil {
		t.Fatal(err)
	}

	missing := filepath.Join(t.TempDir(), ".taito", "extensions", "repo", "folder")
	enabled, err := enabledPlugins("dev", []string{"acme", "basic"}, []string{missing, builtin})

	if err != nil {
		t.Fatal(err)
	}

	if len(enabled) != 2 || enabled[0].directory != "" ||
		enabled[1].directory != filepath.Join(builtin, "basic") {
		t.Fatalf("enabled = %+v", enabled)
	}
}

func TestDatabaseProxyPublishesTheConfiguredPort(t *testing.T) {
	t.Setenv("taito_target_env", "dev")
	t.Setenv("database_proxy_port", "15432")
	t.Setenv("database_port", "5432")

	var output bytes.Buffer

	launch := &host{
		command: "db-proxy:dev",
		args:    []string{"db-proxy:dev"},
		streams: process.IO{Stdout: &output, Stderr: &output},
	}

	if err := launch.publishPorts(false); err != nil || launch.publish != "127.0.0.1:15432:5432" ||
		os.Getenv("taito_db_proxy_host_port") != "15432" {
		t.Fatalf("publish = %q, %v, %q", launch.publish, err, output.String())
	}

	launch = &host{
		command: "db-proxy:dev",
		args:    []string{"db-proxy:dev", "0"},
		streams: process.IO{Stdout: &output, Stderr: &output},
	}

	var status ExitStatus

	if err := launch.publishPorts(false); !errors.As(err, &status) || status != 1 {
		t.Fatalf("invalid port: %v", err)
	}

	launch = &host{command: "db-proxy:dev", args: []string{"db-proxy:dev", "--help"}}

	if err := launch.publishPorts(false); err != nil || launch.publish != "" {
		t.Fatalf("help: %q, %v", launch.publish, err)
	}
}

func TestHostQueuesRunBackgroundRequests(t *testing.T) {
	home := t.TempDir()
	queues, err := newHostQueues(home, "/home/taito")

	if err != nil {
		t.Fatal(err)
	}

	if !strings.HasPrefix(queues.containerForeground, "/home/taito/.taito/tmp/taito-cli.") {
		t.Fatalf("container queue = %q", queues.containerForeground)
	}

	t.Setenv("taito_lib_path", "../../legacy/lib")
	t.Setenv("taito_src_path", "../../legacy/src")

	var output bytes.Buffer

	launch := &host{streams: process.IO{Stdout: &output, Stderr: &output}}

	if err := queues.start(launch); err != nil {
		t.Fatal(err)
	}

	marker := filepath.Join(home, "ran")
	request := "touch '" + marker + "'\n"

	if err := os.WriteFile(queues.background, []byte(request), 0o600); err != nil {
		t.Fatal(err)
	}

	for range 50 {
		if fileExists(marker) {
			break
		}

		<-timeAfter()
	}

	queues.close()

	if !fileExists(marker) {
		t.Fatalf("the background request did not run: %q", output.String())
	}

	if fileExists(queues.background) || fileExists(queues.foreground) {
		t.Fatal("queues were not removed")
	}
}

func timeAfter() <-chan time.Time { return time.After(100 * time.Millisecond) }

func TestRebaseMovesPathsUnderADirectory(t *testing.T) {
	for _, test := range []struct{ path, want string }{
		{"/home/user/.taito/tmp/q", "/home/taito/.taito/tmp/q"},
		{"/home/user", "/home/taito"},
		{"/home/username/x", "/home/username/x"},
		{"/other/x", "/other/x"},
	} {
		if got := rebase(test.path, "/home/user", "/home/taito"); got != test.want {
			t.Errorf("rebase(%q) = %q, want %q", test.path, got, test.want)
		}
	}
}

func TestHostQueueForwardsTheRequestsLeftWhenStopped(t *testing.T) {
	queues := &hostQueues{stop: make(chan struct{})}
	close(queues.stop)

	var shell bytes.Buffer

	// The last line is incomplete; it is passed on once complete only.
	queue := bufio.NewReader(strings.NewReader("first\nsecond\npartial"))

	if err := queues.forward(
		queue,
		&shell,
	); err == nil ||
		!strings.Contains(err.Error(), "incomplete host request: partial") {
		t.Fatalf("dropped the partial request silently: %v", err)
	}

	if shell.String() != "first\nsecond\n" {
		t.Fatalf("forwarded %q", shell.String())
	}
}

func TestRunHostActionRejectsARequestWithoutAKind(t *testing.T) {
	runner := &processtest.Runner{}
	payload := base64.StdEncoding.EncodeToString([]byte(`{"action":"down"}`))

	if err := RunHostAction(
		t.Context(),
		runner,
		process.IO{},
		[]string{payload},
	); err == nil ||
		len(runner.Calls) != 0 {
		t.Fatalf("ran a request without a kind: %v, %q", err, runner.Lines())
	}
}

// A checkout with its Linux runtime runs that runtime without -d; a
// release and a checkout without the runtime keep the mode.
func TestHostRunsTheRuntimeOfACheckout(t *testing.T) {
	checkout := func(files ...string) string {
		root := t.TempDir()

		for _, name := range files {
			path := filepath.Join(root, name)

			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}

			//nolint:gosec // an executable of the fixture
			if err := os.WriteFile(path, nil, 0o755); err != nil {
				t.Fatal(err)
			}
		}

		return root
	}

	for name, test := range map[string]struct {
		root, mode, entrypoint string
		versioned              bool
	}{
		"a checkout with the runtime": {checkout("bin/taito-go-linux"), "dev", "/taito-cli/legacy/src/taito", false},
		"the runtime of one platform": {checkout("bin/taito-go-linux-arm64"), "dev", "/taito-cli/legacy/src/taito", false},
		"a checkout without it":       {checkout("bin/taito-go"), "normal", "taito", false},
		"a release":                   {checkout("bin/taito-go-linux-arm64", "bin/taito-go-linux-amd64"), "normal", "/opt/taito-preview/legacy/src/taito", true},
	} {
		launch := &host{root: test.root, executable: filepath.Join(test.root, "bin", "taito-go")}
		launch.mode = "normal"
		launch.selectEntrypoint("macos", test.versioned)

		if launch.mode != test.mode || launch.entrypoint != test.entrypoint {
			t.Errorf("%s: mode %s, entrypoint %s", name, launch.mode, launch.entrypoint)
		}
	}

	// A binary outside the checkout, which finds it with TAITO_LEGACY_ROOT,
	// keeps the mode.
	launch := &host{
		root:       checkout("bin/taito-go-linux"),
		executable: filepath.Join(t.TempDir(), "taito-go"),
	}
	launch.mode = "normal"
	launch.selectEntrypoint("macos", false)

	if launch.mode != "normal" || launch.entrypoint != "taito" {
		t.Errorf("a binary elsewhere: mode %s, entrypoint %s", launch.mode, launch.entrypoint)
	}
}
