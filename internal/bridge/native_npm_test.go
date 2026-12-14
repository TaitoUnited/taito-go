package bridge

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
)

const testPackage = `{"scripts": {
	"install-ci": "x", "install-dev": "x", "install-all": "x", "install-clean": "x",
	"taito-init": "x", "taito-init:clean": "x", "taito-host-lint": "x",
	"info:prod": "x", "test": "x", "test:server:dev:watch": "x"
}}`

func writePackage(t *testing.T) {
	t.Helper()
	t.Chdir(t.TempDir())

	if err := os.WriteFile("package.json", []byte(testPackage), 0o600); err != nil {
		t.Fatal(err)
	}
}

// hostScripts returns the scripts run on the host through Bash.
func hostScripts(calls []process.Command) string {
	var scripts []string

	for _, call := range calls {
		if len(call.Arguments) > 0 && call.Arguments[0] == "/bin/bash" {
			scripts = append(scripts, call.Arguments[len(call.Arguments)-1])
		}
	}

	return strings.Join(scripts, "\n")
}

func TestFindNPMScriptPrefersOverrides(t *testing.T) {
	scripts := map[string]string{
		"taito-init":      "",
		"init":            "",
		"taito-host-lint": "",
		"info:prod":       "",
	}

	for _, test := range []struct {
		command, env string
		skip         bool
		want         npmScript
	}{
		{"init", "local", false, npmScript{"taito-init", true, false}},
		{"init", "local", true, npmScript{"init", false, false}},
		{"lint", "local", false, npmScript{"taito-host-lint", true, true}},
		{"info", "prod", false, npmScript{"info:prod", false, false}},
	} {
		if got, _ := findNPMScript(
			scripts, test.command, "", test.env, "", test.skip,
		); got != test.want {
			t.Errorf("%s:%s = %+v, want %+v", test.command, test.env, got, test.want)
		}
	}
}

func TestNPMCommandScriptsRunsTheScript(t *testing.T) {
	writePackage(t)
	t.Setenv("taito_hook_command_executed", "")

	env := map[string]string{
		"taito_command":       "test",
		"taito_env":           "dev",
		"taito_target":        "server",
		"taito_skip_override": "false",
	}
	step, output, runner := testStep(t, env, "--watch", "suite", "--fast")

	if err := step.npmCommandScripts(); err != nil {
		t.Fatal(err)
	}

	if want := "npm run -s test:server:dev:watch -- suite --fast"; runner.Lines()[0] != want ||
		!strings.Contains(
			output.String(),
			"Running script 'test:server:dev:watch -- suite --fast'",
		) ||
		os.Getenv("taito_hook_command_executed") != "true" {
		t.Fatalf("ran %q, output %q", runner.Lines(), output.String())
	}

	env = map[string]string{
		"taito_command":       "init",
		"taito_env":           "local",
		"taito_skip_override": "false",
	}
	step, _, _ = testStep(t, env, "--clean")

	if err := step.npmCommandScripts(); !errors.Is(err, errStopChain) {
		t.Fatalf("override: %v", err)
	}

	env = map[string]string{
		"taito_command":       "lint",
		"taito_env":           "local",
		"taito_skip_override": "false",
	}
	step, _, runner = testStep(t, env)

	if err := step.npmCommandScripts(); !errors.Is(err, errStopChain) ||
		!strings.Contains(hostScripts(runner.Calls), "npm run -s taito-host-lint") {
		t.Fatalf("host: %v, %q", err, runner.Lines())
	}
}

func TestNPMCommandScriptsIgnoresCommandsWithoutScripts(t *testing.T) {
	writePackage(t)
	step, output, runner := testStep(
		t,
		map[string]string{"taito_command": "unknown", "taito_env": "local"},
	)

	if err := step.npmCommandScripts(); err != nil || len(runner.Calls) != 0 || output.Len() != 0 {
		t.Fatalf("unknown: %v, %q, %q", err, runner.Lines(), output.String())
	}
}

func TestNPMCommandScriptsSkipsCITestsAndMarksFailures(t *testing.T) {
	writePackage(t)

	env := map[string]string{
		"taito_command": "test",
		"taito_env":     "dev",
		"taito_mode":    "ci",
		"ci_exec_test":  "false",
	}
	step, output, runner := testStep(t, env)

	if err := step.npmCommandScripts(); err != nil || len(runner.Calls) != 0 ||
		!strings.Contains(output.String(), "Skipping test") {
		t.Fatalf("skip: %v, %q", err, runner.Lines())
	}

	env["ci_exec_test"] = "true"
	step, _, runner = testStep(t, env)
	runner.On("npm").Fails(2, "")

	if err := step.npmCommandScripts(); err == nil || !fileExists("taitoflag_test_failed") {
		t.Fatalf("failure: %v", err)
	}
}

func TestNPMInstallRunsThePostinstallScript(t *testing.T) {
	writePackage(t)
	step, _, runner := testStep(t, map[string]string{"taito_mode": "ci"}, "--lock")

	if err := step.npmInstall(); err != nil {
		t.Fatal(err)
	}

	scripts := hostScripts(runner.Calls)

	if !strings.Contains(scripts, "  npm ci\n") || !strings.Contains(scripts, " install-ci\n") {
		t.Fatalf("scripts %q", scripts)
	}

	step, _, runner = testStep(
		t,
		map[string]string{"taito_npm_use_yarn": "true"},
		"--all",
		"--clean",
	)
	runner.On("/bin/bash").Returns("")

	if err := step.npmInstall(); err != nil {
		t.Fatal(err)
	}

	scripts = hostScripts(runner.Calls)

	for _, want := range []string{"yarn run install-clean", "Deleting all node_modules", "  yarn install\n", "yarn run install-all"} {
		if !strings.Contains(scripts, want) {
			t.Fatalf("scripts lack %q:\n%s", want, scripts)
		}
	}
}

func TestNPMCleanOnlyForItsTarget(t *testing.T) {
	writePackage(t)
	step, _, runner := testStep(t, map[string]string{"taito_target": "client"})

	if err := step.npmClean(); err != nil || len(runner.Calls) != 0 {
		t.Fatalf("other target: %v, %q", err, runner.Lines())
	}

	step, _, runner = testStep(t, map[string]string{"taito_target": "npm"})

	if err := step.npmClean(); err != nil ||
		!strings.Contains(hostScripts(runner.Calls), "Deleting all node_modules") {
		t.Fatalf("npm target: %v, %q", err, runner.Lines())
	}
}

func TestNPMScriptPlans(t *testing.T) {
	t.Chdir(t.TempDir())
	step, _, _ := testStep(t, map[string]string{"taito_command": "init", "taito_env": "local"})

	if npmScriptApplies(step) {
		t.Fatal("applies without package.json")
	}

	writePackage(t)

	for _, test := range []struct {
		env  map[string]string
		want string
	}{
		{map[string]string{"taito_command": "init", "taito_env": "local"}, "Run package.json script 'taito-init' instead of the remaining steps"},
		{map[string]string{"taito_command": "info", "taito_env": "prod"}, "Run package.json script 'info:prod'"},
		{map[string]string{"taito_command": "test", "taito_env": "dev", "taito_mode": "ci"}, "Skip the test because ci_exec_test is not true"},
	} {
		step, _, _ := testStep(t, test.env)

		if !npmScriptApplies(step) || npmScriptPlan(step) != test.want {
			t.Errorf("%v: %q", test.env, npmScriptPlan(step))
		}
	}

	for _, command := range []string{"build-release", "unknown"} {
		step, _, _ = testStep(
			t,
			map[string]string{
				"taito_command":       command,
				"taito_env":           "dev",
				"taito_skip_override": "true",
			},
		)

		if npmScriptApplies(step) {
			t.Fatalf("applies to %s", command)
		}
	}
}
