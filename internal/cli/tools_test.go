package cli

import (
	"slices"
	"strings"
	"testing"
)

func TestContainerModeRunsToolsInTheImage(t *testing.T) {
	config := fixtureConfig + "tools:\n  image: example.com/tools:1\n"

	t.Setenv(toolsModeVariable, "container")
	t.Setenv(toolsOptionsVariable, "--network host")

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
