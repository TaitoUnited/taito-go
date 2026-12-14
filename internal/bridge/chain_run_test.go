package bridge

import (
	"bytes"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

func TestRunChainHandoff(t *testing.T) {
	first := "/extension with spaces/runtime/hooks/pre-20"
	next := "/extension with spaces/runtime/status-50"

	for _, test := range []struct {
		name, display, step string
	}{
		{name: "planned", display: first + " " + next, step: first},
		{name: "replacement", display: "/custom/status-30", step: "/custom/status-30"},
		{name: "cleared"},
	} {
		t.Run(test.name, func(t *testing.T) {
			runner := &processtest.Runner{}
			runner.On("/bin/bash").Fails(47, "")

			env := map[string]string{
				"TAITO_GO_CALL_CHAIN": first + "\n" + next,
				"taito_command_chain": test.display,
				"taito_quiet":         "true",
			}
			err := RunChain(
				t.Context(),
				runner,
				process.IO{},
				lookupIn(env),
				[]string{"two words", "a\nb", ""},
			)

			if test.step == "" {
				if err != nil || len(runner.Calls) != 0 {
					t.Fatalf("cleared chain ran %v and returned %v", runner.Lines(), err)
				}

				return
			}

			var status interface{ ExitCode() int }

			if !errors.As(err, &status) || status.ExitCode() != 47 || len(runner.Calls) != 1 {
				t.Fatalf("ran %v and returned %v", runner.Lines(), err)
			}

			call := runner.Calls[0]
			want := []string{
				"/bin/bash",
				"-c",
				`exec "$@"`,
				"--",
				test.step,
				"two words",
				"a\nb",
				"",
			}

			if !slices.Equal(call.Arguments, want) {
				t.Fatalf("ran %v, want %v", call.Arguments, want)
			}

			if test.step == first &&
				!slices.Contains(processEnv(call), "TAITO_GO_CALL_CHAIN="+next) {
				t.Fatalf("missing continuation in %v", processEnv(call))
			}
		})
	}
}

func TestRunChainResolvesGoStepsByReference(t *testing.T) {
	runner := &processtest.Runner{}

	var output bytes.Buffer

	next := "/extension/acme/random-string-60"
	env := map[string]string{
		"taito_cli_path": "/cli", "taito_command": "random-string",
		"TAITO_GO_CALL_CHAIN": "go:/basic/random\n" + next,
		"taito_command_chain": "go:/basic/random " + next,
		"H1s":                 "[", "H1e": "]",
	}
	getenv := lookupIn(env)

	if err := RunChain(
		t.Context(),
		runner,
		process.IO{Stdout: &output},
		getenv,
		[]string{"12"},
	); err != nil {
		t.Fatal(err)
	}

	// Go prints the titles of handler files too.
	lines := strings.Split(output.String(), "\n")

	if len(lines) != 6 || lines[1] != "[basic]" || len(lines[2]) != 12 || lines[4] != "[acme]" ||
		len(runner.Calls) != 1 {
		t.Fatalf("output %q, ran %v", output.String(), runner.Lines())
	}

	call := runner.Calls[0]

	if call.Arguments[4] != next || call.Arguments[5] != "12" ||
		!slices.Contains(processEnv(call), "taito_plugin_path=/extension/acme") ||
		!slices.Contains(processEnv(call), "TAITO_GO_CALL_CHAIN=") {
		t.Fatalf("ran %v with %v", call.Arguments, processEnv(call))
	}

	env["taito_command"] = "version"

	if err := RunChain(
		t.Context(),
		runner,
		process.IO{Stdout: &output},
		lookupIn(env),
		nil,
	); err == nil ||
		!strings.Contains(err.Error(), "unknown workflow step go:/basic/random") {
		t.Fatalf("resolved a step of another command: %v", err)
	}
}

func TestRunChainPassesStateToLaterSteps(t *testing.T) {
	runner := &processtest.Runner{}
	next := "/extension/acme/hooks/pre-30"
	env := map[string]string{
		"taito_cli_path": "/cli", "taito_command": "test", "taito_quiet": "true",
		"TAITO_GO_CALL_CHAIN": "go:/basic/ci.secrets\ngo:/basic/ci.secrets\n" + next,
	}
	env["taito_command_chain"] = strings.ReplaceAll(env["TAITO_GO_CALL_CHAIN"], "\n", " ")

	if err := RunChain(
		t.Context(),
		runner,
		process.IO{Stdout: io.Discard},
		lookupIn(env),
		nil,
	); err != nil {
		t.Fatal(err)
	}

	if len(runner.Calls) != 1 ||
		!slices.Contains(processEnv(runner.Calls[0]), "basic_cicd_secrets_already_fetched=true") {
		t.Fatalf("ran %v", runner.Calls)
	}

	if os.Getenv("basic_cicd_secrets_already_fetched") != "" {
		t.Fatal("the state leaked into the process environment")
	}
}

// lookupIn looks variables up in env.
func lookupIn(env map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		value, ok := env[name]
		return value, ok
	}
}

func TestChainHasPluginMatchesWholeNames(t *testing.T) {
	step, _, _ := testStep(t, map[string]string{
		"taito_commands_only_chain": "go:/gcp-run/services.status /cli/plugins/postgres-db/db-connect-50 " +
			"/cli/plugins/mongodb/hooks/pre-50 ext:/project/taito-extension.yaml#terraform/x",
	})

	for plugin, want := range map[string]bool{"gcp-run": true, "run": false, "postgres-db": true, "terraform": false, "mongodb": true} {
		if got := step.chainHasPlugin(plugin); got != want {
			t.Errorf("chainHasPlugin(%q) = %v", plugin, got)
		}
	}

	for suffix, want := range map[string]bool{"db": true, "run": true, "status": false, "godb": false} {
		if got := step.chainHasPluginSuffix(suffix); got != want {
			t.Errorf("chainHasPluginSuffix(%q) = %v", suffix, got)
		}
	}
}

func TestTracesLeaveOutTheChainStateAndTheAdminKey(t *testing.T) {
	var trace bytes.Buffer

	runner := &processtest.Runner{}
	step, _, _ := testStep(t, nil)
	step.runner = process.Traced(runner, &trace)
	step.state = newChainState()
	step.set("secret_value_0", "hunter2")

	if err := step.run(process.New("", "kubectl", "get", "pods")); err != nil {
		t.Fatal(err)
	}

	if strings.Contains(trace.String(), "hunter2") ||
		!slices.Contains(runner.Calls[0].Inherited, "secret_value_0=hunter2") {
		t.Fatalf("traced %q, passed %q", trace.String(), runner.Calls[0].Inherited)
	}

	command := process.New("", "docker", "run", "-e", "taito_admin_key", "image")
	command.Secrets = []string{"taito_admin_key=k3y"}

	if paged := (&host{}).pager(
		command,
	); strings.Contains(paged.String(), "k3y") ||
		!slices.Equal(paged.Secrets, command.Secrets) {
		t.Fatalf("paged %q with %q", paged.String(), paged.Secrets)
	}
}
