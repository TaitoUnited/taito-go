package bridge

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// unknownCommandEnv sets up a 1.x reference with one command and the
// variables of an unknown command.
func unknownCommandEnv(t *testing.T, command string) {
	t.Helper()

	cli := t.TempDir()
	help := "QUICK EXAMPLES\n\n  DB\n    db connect   # Connect\n\nOPTIONS\n\n" +
		"PROJECT: DATABASE OPERATIONS\n\n  db connect\n    Access database\n\n"

	if err := os.WriteFile(filepath.Join(cli, "help.txt"), []byte(help), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("taito_cli_path", cli)
	t.Setenv("taito_project_path", t.TempDir())
	t.Setenv("taito_command", command)
	t.Setenv("taito_orig_command", command)
	t.Setenv("taito_target_env", "local")
	t.Setenv("taito_commands_only_chain", "")
	t.Setenv("H1Ps", `\x1B[95m`)
	t.Setenv("H1Pe", `\x1B[0m`)
	t.Setenv("taito_command_context_prefix", `\x1B[95mnosuchthing\x1B[0m `)
	t.Setenv("TAITO_GO_CALL_CHAIN", "go:/basic/command.finish")
}

func TestPlanOfAnUnknownCommandFails(t *testing.T) {
	run, out := testRuntime(t)
	unknownCommandEnv(t, "nosuchthing")

	run.command = "nosuchthing"
	err := run.writePlan()

	var status ExitStatus

	if !errors.As(err, &status) || status != 1 {
		t.Fatalf("writePlan = %v, want exit 1", err)
	}

	if text := out.String(); !strings.Contains(text, "Unknown command: 'nosuchthing'.") ||
		strings.Contains(text, "Workflow") {
		t.Fatalf("plan:\n%s", text)
	}

	// Commands that command.finish completes on its own still plan.
	out.Reset()
	t.Setenv("taito_orig_command", "init")

	run.command = "init"

	if err := run.writePlan(); err != nil || !strings.Contains(out.String(), "Workflow init") {
		t.Fatalf("init plan: %v\n%s", err, out.String())
	}

	out.Reset()

	run.command, run.params = "env-apply", []string{"--start"}

	if err := run.writePlan(); err != nil {
		t.Fatalf("env-apply --start plan: %v\n%s", err, out.String())
	}

	// A handler implements the command.
	out.Reset()
	t.Setenv("taito_commands_only_chain", "/plugins/kubectl/status-50")

	run.command, run.params = "nosuchthing", nil

	if err := run.writePlan(); err != nil {
		t.Fatalf("implemented plan: %v\n%s", err, out.String())
	}
}

func TestUnknownCommandReport(t *testing.T) {
	for _, test := range []struct {
		command string
		want    []string
		not     []string
	}{
		{
			command: "nosuchthing",
			want:    []string{"Unknown command: 'nosuchthing'.", "taito-go -h"},
			not:     []string{"QUICK EXAMPLES", "COMMANDS", "colon", "Perhaps", "\x1b"},
		},
		{
			command: "db-conect",
			want:    []string{"Unknown command: 'db conect'.", "Perhaps you meant one of these:", "QUICK EXAMPLES", "db connect"},
			not:     []string{"colon", "\x1b"},
		},
	} {
		t.Run(test.command, func(t *testing.T) {
			run, out := testRuntime(t)
			unknownCommandEnv(t, test.command)
			t.Setenv("taito_plugin_path", "/plugins/basic")
			t.Setenv("H1s", `\x1B[92m[`)
			t.Setenv("H1e", `]\x1B[0m`)

			step := run.step()
			err := step.unknownCommand()

			var status ExitStatus

			if !errors.As(err, &status) || status != 1 {
				t.Fatalf("unknownCommand = %v", err)
			}

			for _, want := range test.want {
				if !strings.Contains(out.String(), want) {
					t.Errorf("lacks %q:\n%q", want, out.String())
				}
			}

			for _, not := range test.not {
				if strings.Contains(out.String(), not) {
					t.Errorf("has %q:\n%q", not, out.String())
				}
			}
		})
	}
}

// A pre or post hook of a legacy extension runs around a command but does
// not implement it, so the plan of an unknown command fails as the run
// would; a handler file of the command implements it.
func TestPlanCountsOnlyLegacyHandlersThatImplementTheCommand(t *testing.T) {
	run, out := testRuntime(t)
	unknownCommandEnv(t, "nosuchthing")

	extension := t.TempDir()
	hook := filepath.Join(extension, "acme", "hooks", "pre-20")
	handler := filepath.Join(extension, "acme", "nosuchthing-50")

	for _, file := range []string{hook, handler} {
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(file, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	run.command = "nosuchthing"

	t.Setenv("TAITO_GO_CALL_CHAIN", hook+"\ngo:/basic/command.finish")

	var status ExitStatus

	if err := run.writePlan(); !errors.As(err, &status) ||
		!strings.Contains(out.String(), "Unknown command") {
		t.Fatalf("plan with a hook only = %v\n%s", err, out.String())
	}

	out.Reset()
	t.Setenv("TAITO_GO_CALL_CHAIN", hook+"\n"+handler+"\ngo:/basic/command.finish")

	if err := run.writePlan(); err != nil ||
		!strings.Contains(out.String(), "legacy extension handler") {
		t.Fatalf("plan with a handler = %v\n%s", err, out.String())
	}
}
