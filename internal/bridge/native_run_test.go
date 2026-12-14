package bridge

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestRunHooks(t *testing.T) {
	scripts := t.TempDir()

	for _, name := range []string{"taito-build", "taito-build#post.sh"} {
		if err := os.WriteFile(filepath.Join(scripts, name), nil, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	t.Setenv("run_bg_for_docker", "serve")
	t.Setenv("run_for_docker", "prepare")
	t.Setenv("run_for_npm", "unused")
	t.Setenv("run_after_for_docker", "finish")

	env := map[string]string{
		"taito_command": "build", "run_scripts_location": scripts,
		"taito_commands_only_chain": "/cli/plugins/docker/build-50",
	}
	step, out, runner := testStep(t, env, "web")
	step.state = newChainState()
	continued := false
	step.next = func(args []string) error {
		continued = slices.Equal(args, []string{"web"})
		return nil
	}
	before := runApplies([]string{"run_bg_for_", "run_for_"}, "")

	if !before(step) {
		t.Fatal("the before step does not apply")
	}

	// The step continues the chain itself, to stop the background command after it.
	if err := step.runBeforeCommand(); !errors.Is(err, errStopChain) || !continued {
		t.Fatal(err)
	}

	script := filepath.Join(scripts, "taito-build")
	ran := runner.Lines()
	slices.Sort(ran)

	want := []string{
		"/bin/bash -c 'taito::execute_with_ssh_agent \"$@\"' -- " + script + " web",
		"sh -c prepare",
		"sh -c serve",
	}

	if !slices.Equal(ran, want) {
		t.Fatalf("ran %q before the chain, want %q", ran, want)
	}

	if value, _ := step.state.lookup("taito_hook_command_executed"); value != "true" ||
		!strings.Contains(out.String(), "Running script "+script+":") {
		t.Fatalf("executed %q, output %q", value, out.String())
	}

	runner.Calls = nil

	if err := step.runAfterCommand(); err != nil {
		t.Fatal(err)
	}

	want = []string{
		"/bin/bash -c 'taito::execute_with_ssh_agent \"$@\"' -- '" + script + "#post.sh' web",
		"sh -c finish",
	}

	if !slices.Equal(runner.Lines(), want) {
		t.Fatalf("ran %q after the chain, want %q", runner.Lines(), want)
	}

	env["taito_commands_only_chain"], env["taito_command"] = "/cli/plugins/kubectl/build-50", "deploy"

	if before(step) || runApplies([]string{"run_after_for_"}, "#post.sh")(step) {
		t.Fatal("the steps apply without commands or scripts")
	}

	delete(env, "run_scripts_location")

	if !before(step) || step.runBeforeCommand() == nil {
		t.Fatal("ran without run_scripts_location")
	}
}
