package bridge

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
)

func TestListEnvironmentBranches(t *testing.T) {
	step, out, _ := testStep(t, map[string]string{"taito_environments": "dev preprod stag prod"})

	if err := step.listEnvironmentBranches(); err != nil ||
		out.String() != "dev preprod stag master\n" {
		t.Fatalf("%q, %v", out.String(), err)
	}
}

func TestPrintGitConventionsRunsOnTheHost(t *testing.T) {
	step, _, runner := testStep(t, nil)

	if err := step.printGitConventions(); err != nil || len(runner.Calls) != 1 {
		t.Fatalf("%v, %q", err, runner.Lines())
	}

	script := runner.Calls[0].Arguments[4]

	if !strings.HasPrefix(
		script,
		"\nif git rev-parse --is-inside-work-tree > /dev/null; then\n  echo 'Version control conventions'\n  echo\n",
	) ||
		!strings.Contains(
			script,
			"  echo '- Naming with feat/ prefix, for example: feat/delete-user.'\n",
		) {
		t.Fatalf("script %s", script)
	}
}

func TestSwitchEnvironmentBranch(t *testing.T) {
	// CI/CD switches in the container.
	env := map[string]string{"taito_branch": "master", "taito_mode": "ci"}
	step, _, runner := testStep(t, env, "dev")
	runner.On("git", "check-ref-format").Respond = func(command process.Command) string { return command.Arguments[3] }

	if err := step.switchEnvironmentBranch(); err != nil {
		t.Fatal(err)
	}

	want := []string{
		"git switch -- master",
		"git branch --set-upstream-to=origin/master master",
	}

	if !slices.Equal(runner.Lines()[4:], want) {
		t.Fatalf("ran %q", runner.Lines())
	}

	// The launcher switches on the host.
	queue := filepath.Join(t.TempDir(), "queue")

	if err := os.WriteFile(queue, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("taito_go_host_executable", "/bin/taito-go")
	t.Setenv("taito_run_fg", queue)
	env["taito_mode"], env["taito_go_host_executable"], env["taito_run_fg"] = "", "/bin/taito-go", queue

	if err := step.switchEnvironmentBranch(); err != nil {
		t.Fatal(err)
	}

	if data, _ := os.ReadFile(
		queue,
	); !strings.HasPrefix(
		string(data),
		"'/bin/taito-go' "+HostActionCommand+" '",
	) {
		t.Fatalf("queue %q", data)
	}

	// Without the launcher, a script runs on the host.
	delete(env, "taito_run_fg")

	step.args = []string{"prod"}
	runner.Calls = nil

	if err := step.switchEnvironmentBranch(); err != nil {
		t.Fatal(err)
	}

	script := runner.Calls[0].Arguments[4]

	for _, want := range []string{
		"read -p 'Creating a new branch master from master. Do you want to continue? [Y/n] ' -n 1 -r confirm",
		"git checkout -b master\n", "git branch --set-upstream-to=origin/master master\n",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("script lacks %q:\n%s", want, script)
		}
	}
}

func TestMergeEnvironmentBranches(t *testing.T) {
	t.Chdir(t.TempDir())

	if err := os.WriteFile("CONFIGURATION.md", []byte("* [ ] All done\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	env := map[string]string{
		"taito_env_merges":       "dev->test test->stag stag->master",
		"taito_env_merge_source": "test",
		"taito_env_merge_dest":   "master",
		"taito_mode":             "ci",
		"taito_ci_provider":      "local",
		"taito_project":          "acme",
	}
	step, out, runner := testStep(t, env, "--force")

	if err := step.mergeEnvironmentBranches(); err != nil || len(runner.Calls) != 2 {
		t.Fatalf("%v, %q", err, runner.Lines())
	}

	first, last := runner.Calls[0].Arguments[4], runner.Calls[1].Arguments[4]

	if !strings.Contains(first, "echo -e 'Merging test -> stag'\n") ||
		!strings.Contains(first, "git fetch origin test:stag\n") ||
		strings.Contains(first, "read -p") {
		t.Fatalf("first merge %s", first)
	}

	if !strings.Contains(last, "git push --no-verify --force-with-lease origin master\n") ||
		!strings.Contains(
			last,
			"echo 'TIP: Run '\\''taito-go ci run:prod'\\'' to execute CI/CD locally.'",
		) {
		t.Fatalf("last merge %s", last)
	}

	if strings.Count(
		out.String(),
		"WARNING: This project has not yet been fully configured.",
	) != 1 {
		t.Fatalf("output %q", out.String())
	}

	// The merges stop at the destination, and ask outside CI/CD.
	env["taito_env_merge_dest"], env["taito_mode"] = "stag", ""
	step.args, runner.Calls = nil, nil

	if err := step.mergeEnvironmentBranches(); err != nil || len(runner.Calls) != 1 {
		t.Fatalf("%v, %q", err, runner.Lines())
	}

	if script := runner.Calls[0].Arguments[4]; !strings.Contains(
		script,
		`read -p "Do you want to continue? [Y/n] "`,
	) ||
		!strings.Contains(script, "git push --no-verify origin stag\n") {
		t.Fatalf("script %s", script)
	}
}
