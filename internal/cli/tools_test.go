package cli

import (
	"net"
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

	out := invoke(t, config, "kubernetes", "scale", "web", "3")

	if out.err != nil || len(out.runner.Calls) == 0 {
		t.Fatalf("scale: %v", out.err)
	}

	for _, call := range out.runner.Calls {
		args := call.Arguments
		image := slices.Index(args, "example.com/tools:1")

		if image < 0 || !slices.Equal(args[:3], []string{"docker", "run", "--rm"}) || args[image+1] != "--context" ||
			!slices.Equal(args[image-2:image], []string{"--entrypoint", "kubectl"}) || !slices.Contains(args, "host") {
			t.Errorf("not kubectl in the tools image: %q", args)
		}
	}

	// TAITO_TOOLS_IMAGE overrides tools.image.
	t.Setenv(toolsImageVariable, "local/tools:dev")

	out = invoke(t, config, "kubernetes", "scale", "web", "3")

	if out.err != nil || !strings.Contains(out.runner.Text(), "--entrypoint kubectl local/tools:dev ") {
		t.Fatalf("scale with %s: %v\n%s", toolsImageVariable, out.err, out.runner.Text())
	}

	// Without an image a tool cannot run, and a command without tools can.
	t.Setenv(toolsImageVariable, "")

	out = invoke(t, fixtureConfig, "kubernetes", "scale", "web", "3")

	if out.err == nil || !strings.Contains(out.err.Error(), "container mode needs a tools image") {
		t.Errorf("scale without an image: %v", out.err)
	}

	if out := invoke(t, fixtureConfig, "config", "validate"); out.err != nil {
		t.Errorf("config validate without an image: %v", out.err)
	}

	// On the host, which is also the default, nothing is wrapped.
	t.Setenv(toolsModeVariable, "host")

	out = invoke(t, config, "kubernetes", "scale", "web", "3")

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

	if len(reachable.Calls) != 1 || !strings.Contains(reachable.Text(), "--entrypoint bash tools:1 -c ") {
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

	if len(unreachable.Calls) != 1 || strings.Count(note.String(), "enable host networking") != 1 {
		t.Errorf("checks: %s\nnote: %s", unreachable.Text(), note.String())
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
