package cli

import (
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

func TestContainerModeRunsToolsInTheImage(t *testing.T) {
	config := fixtureConfig + "tools:\n  image: example.com/tools:1\n"

	t.Setenv(toolsModeVariable, "container")
	t.Setenv(toolsNetworkVariable, "host")

	out := invoke(t, config, "kubernetes", "scale", "--env", "local", "web", "3")

	if out.err != nil || len(out.runner.Calls) == 0 {
		t.Fatalf("scale: %v", out.err)
	}

	for _, call := range out.runner.Calls {
		args := call.Arguments
		image := slices.Index(args, "example.com/tools:1")

		if image < 0 || !slices.Equal(args[:4], []string{"docker", "run", "--rm", "--init"}) || args[image+1] != "--context" ||
			!slices.Equal(args[image-2:image], []string{"--entrypoint", "kubectl"}) || !slices.Contains(args, "host") {
			t.Errorf("not kubectl in the tools image: %q", args)
		}
	}

	// A plan shows the tool commands, and names the image they run in.
	if out := invoke(t, config, "kubernetes", "scale", "--env", "local", "web", "3", "--plan"); out.err != nil || len(out.runner.Calls) != 0 ||
		!strings.Contains(out.stdout, "Tools image    example.com/tools:1\n") || !strings.Contains(out.stdout, `["kubectl" `) {
		t.Errorf("plan: %v\n%s", out.err, out.stdout)
	}

	// TAITO_TOOLS_IMAGE overrides tools.image.
	t.Setenv(toolsImageVariable, "local/tools:dev")

	out = invoke(t, config, "kubernetes", "scale", "--env", "local", "web", "3")

	if out.err != nil || !strings.Contains(out.runner.Text(), "--entrypoint kubectl local/tools:dev ") {
		t.Fatalf("scale with %s: %v\n%s", toolsImageVariable, out.err, out.runner.Text())
	}

	// Without an image a tool cannot run, and a command without tools can.
	t.Setenv(toolsImageVariable, "")

	out = invoke(t, fixtureConfig, "kubernetes", "scale", "--env", "local", "web", "3")

	if out.err == nil || !strings.Contains(out.err.Error(), "container mode needs a tools image") {
		t.Errorf("scale without an image: %v", out.err)
	}

	if out := invoke(t, fixtureConfig, "config", "validate"); out.err != nil {
		t.Errorf("config validate without an image: %v", out.err)
	}

	// On the host nothing is wrapped.
	t.Setenv(toolsModeVariable, "host")

	out = invoke(t, config, "kubernetes", "scale", "--env", "local", "web", "3")

	if out.err != nil || out.runner.Calls[0].Arguments[0] != "kubectl" {
		t.Errorf("host mode: %v, %s", out.err, out.runner.Text())
	}

	t.Setenv(toolsModeVariable, "docker")

	if out := invoke(t, config, "version"); out.err == nil || !strings.Contains(out.err.Error(), "TAITO_TOOLS must be host or container") {
		t.Errorf("unknown mode: %v", out.err)
	}
}

func TestToolsNetworkIsCheckedOnce(t *testing.T) {
	home := t.TempDir()

	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	t.Setenv("DOCKER_HOST", "unix:///test.sock")
	t.Setenv(toolsImageVariable, "tools:1")

	app := &App{Stderr: &strings.Builder{}}

	// The check connects from the container to a port of taito.
	connect := func(command process.Command) string {
		script := command.Arguments[len(command.Arguments)-1]

		if connection, err := net.Dial("tcp", "127.0.0.1:"+script[strings.LastIndex(script, "/")+1:]); err == nil {
			_ = connection.Close()
		}

		return ""
	}

	reachable := &processtest.Runner{}
	reachable.On("docker", "run", "--rm", "--network", "host").Respond = connect

	for range 2 {
		if network := app.toolsNetwork(reachable); network != process.HostNetwork {
			t.Fatalf("network = %q", network)
		}
	}

	// The check never pulls the image.
	if len(reachable.Calls) != 1 || !strings.Contains(reachable.Text(), "--pull=never --entrypoint bash tools:1 -c ") {
		t.Errorf("checks: %s", reachable.Text())
	}

	// Another Docker endpoint is checked again. A container that does not
	// reach the host gets the default network, with a note.
	t.Setenv("DOCKER_HOST", "unix:///other.sock")

	var note strings.Builder

	app.Stderr = &note
	unreachable := &processtest.Runner{}
	unreachable.On("docker", "run").Fails(1, "")

	for range 2 {
		if network := app.toolsNetwork(unreachable); network != bridgeNetwork {
			t.Fatalf("network = %q", network)
		}
	}

	if len(unreachable.Calls) != 1 || strings.Count(note.String(), "With Docker Desktop") != 1 {
		t.Errorf("checks: %s\nnote: %s", unreachable.Text(), note.String())
	}

	// The answer for the first endpoint is still remembered.
	t.Setenv("DOCKER_HOST", "unix:///test.sock")

	if network := app.toolsNetwork(reachable); network != process.HostNetwork || len(reachable.Calls) != 1 {
		t.Errorf("network = %q, checks: %s", network, reachable.Text())
	}

	// Without the image there is no answer to remember.
	t.Setenv("DOCKER_HOST", "unix:///third.sock")

	missing := &processtest.Runner{}
	missing.On("docker", "run").Fails(125, "Unable to find image")

	for range 2 {
		if network := app.toolsNetwork(missing); network != bridgeNetwork {
			t.Fatalf("network = %q", network)
		}
	}

	if len(missing.Calls) != 2 {
		t.Errorf("checks: %s", missing.Text())
	}

	// An explicit network needs no check.
	t.Setenv(toolsNetworkVariable, "project_default")

	if network := app.toolsNetwork(missing); network != "project_default" || len(missing.Calls) != 2 {
		t.Errorf("network = %q, checks: %s", network, missing.Text())
	}
}

// Nobody chose a mode: a project with a tools image runs its tools in it,
// and the user settings choose otherwise.
func TestToolsModeDefaultsToTheImage(t *testing.T) {
	home := t.TempDir()
	t.Setenv("TAITO_HOME", home)
	t.Setenv(toolsNetworkVariable, "host")

	settings := func(content string) {
		t.Helper()

		if err := os.MkdirAll(filepath.Join(home, ".taito"), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(filepath.Join(home, ".taito", "settings.yaml"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	first := func(config string) string {
		t.Helper()

		out := invoke(t, config, "kubernetes", "scale", "--env", "local", "web", "3")

		if out.err != nil || len(out.runner.Calls) == 0 {
			t.Fatalf("scale: %v", out.err)
		}

		return strings.Join(out.runner.Calls[0].Arguments, " ")
	}

	withImage := fixtureConfig + "tools:\n  image: example.com/tools:1\n"

	if got := first(withImage); !strings.Contains(got, "--entrypoint kubectl example.com/tools:1 ") {
		t.Errorf("a project with an image: %s", got)
	}

	if got := first(fixtureConfig); !strings.HasPrefix(got, "kubectl ") {
		t.Errorf("a project without an image: %s", got)
	}

	// Without Docker the tools of PATH are all there is.
	found := lookPath
	lookPath = func(string) (string, error) { return "", os.ErrNotExist }

	out := invoke(t, withImage, "kubernetes", "scale", "--env", "local", "web", "3")

	lookPath = found

	if out.err != nil || out.runner.Calls[0].Arguments[0] != "kubectl" || !strings.Contains(out.stderr, "Docker is not installed") {
		t.Errorf("without Docker: %v, %s\n%s", out.err, out.runner.Text(), out.stderr)
	}

	out = invoke(t, fixtureConfig, "doctor")

	if !strings.Contains(out.stdout, "host (no tools image is set)") {
		t.Errorf("doctor does not tell why the tools run on the host:\n%s", out.stdout)
	}

	// The image of the user settings serves projects without one.
	t.Setenv(toolsNetworkVariable, "")
	settings("tools:\n  image: example.com/mine:2\n  network: mine\n")

	if got := first(fixtureConfig); !strings.Contains(got, "--network mine ") || !strings.Contains(got, "--entrypoint kubectl example.com/mine:2 ") {
		t.Errorf("the image of the user settings: %s", got)
	}

	if got := first(withImage); !strings.Contains(got, "--entrypoint kubectl example.com/tools:1 ") {
		t.Errorf("the image of the project comes first: %s", got)
	}

	t.Setenv(toolsNetworkVariable, "host")

	// The mode of the user settings, which TAITO_TOOLS overrides.
	settings("tools:\n  mode: host\n")

	if got := first(withImage); !strings.HasPrefix(got, "kubectl ") {
		t.Errorf("host mode in the user settings: %s", got)
	}

	t.Setenv(toolsModeVariable, "container")

	if got := first(withImage); !strings.HasPrefix(got, "docker run ") {
		t.Errorf("%s over the user settings: %s", toolsModeVariable, got)
	}

	t.Setenv(toolsModeVariable, "")

	for content, message := range map[string]string{
		"tools:\n  mode: docker\n": "tools.mode must be host or container",
		"tools:\n  mod: host\n":    "field mod not found",
	} {
		settings(content)

		if out := invoke(t, fixtureConfig, "version"); out.err == nil || !strings.Contains(out.err.Error(), message) {
			t.Errorf("settings %q: %v", content, out.err)
		}
	}
}
