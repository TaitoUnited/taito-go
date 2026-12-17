package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

// hookTaskRun makes the plugin of the fixture hook task run.
func hookTaskRun(t *testing.T) func(directory string) {
	t.Helper()

	return func(directory string) {
		manifest := filepath.Join(directory, "plugin", "taito-plugin.yaml")
		data, err := os.ReadFile(manifest)

		if err != nil {
			t.Fatal(err)
		}

		hooked := strings.ReplaceAll(
			string(data), "commands: [deploy, fixture hello]", "commands: [task run]",
		)

		if hooked == string(data) {
			t.Fatal("the fixture has no hook to move")
		}

		if err := os.WriteFile(manifest, []byte(hooked), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// The steps of a parallel step all reach the hooks at once: the before
// hook runs once, and before each of them.
func TestParallelStepsStartTheHooksOnce(t *testing.T) {
	config := strings.Replace(pluginConfig, "tasks:\n", "tasks:\n  both:\n    commands:\n"+
		"      - parallel:\n          - command: [echo, a]\n          - command: [echo, b]\n"+
		"          - command: [echo, c]\n", 1)

	for range 20 {
		runner := &processtest.Runner{}
		out := invokePluginsWith(t, runner, config, hookTaskRun(t), "task", "run", "both")

		if out.err != nil {
			t.Fatal(out.err, out.stderr)
		}

		got := programs(runner)

		if len(got) != 5 || got[0] != "hook before" || got[4] != "hook after" {
			t.Fatalf("programs %q", got)
		}
	}
}

// A task of one command would take the place of taito, and the hooks
// would never run.
func TestTaskWithHooksIsNotExecuted(t *testing.T) {
	previous := execProcess
	execProcess = func(_ string, argv, _ []string) error {
		t.Errorf("replaced taito with %q", argv)

		return nil
	}

	t.Cleanup(func() { execProcess = previous })

	runner := &processtest.Runner{}
	out := invokePluginsWith(t, runner, pluginConfig, hookTaskRun(t), "task", "run", "build")

	if out.err != nil {
		t.Fatal(out.err, out.stderr)
	}

	if got := programs(runner); len(got) != 3 || got[0] != "hook before" || got[2] != "hook after" {
		t.Errorf("programs %q", got)
	}
}

func TestMigrationTaskAsksTheQuestionOfTheTask(t *testing.T) {
	tasks := "  db-add:\n    confirm: Really add?\n    command: [echo, added]\ndatabases:\n" +
		"  database: {dialect: postgres, host: localhost, name: demo, user: admin, " +
		"migrate: {add: db-add}}\n"

	out := runTasks(t, tasks, "database", "migrate", "add", "database", "x")

	if out.err == nil || !strings.Contains(out.err.Error(), "pass --yes") {
		t.Errorf("without --yes: error %v, output %q", out.err, out.stdout)
	}

	if out := runTasks(
		t,
		tasks,
		"database",
		"migrate",
		"add",
		"--yes",
		"database",
		"x",
	); out.err != nil {
		t.Errorf("with --yes: %v\n%s", out.err, out.stderr)
	}
}

// An interrupt is not an error of a step that ignoreError may pass over.
func TestParallelIgnoreErrorDoesNotIgnoreAnInterrupt(t *testing.T) {
	directory := t.TempDir()
	config := "version: 1\nname: shop\ntasks:\n  both:\n    commands:\n      - parallel:\n" +
		"          - {command: sleep 5, ignoreError: true}\n" +
		"          - {command: sleep 5, ignoreError: true}\n      - command: echo next\n"

	if err := os.WriteFile(
		filepath.Join(directory, "taito.yaml"),
		[]byte(config),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)

	defer cancel()

	var stdout, stderr bytes.Buffer

	app := &App{Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Dir: directory}

	if err := run(ctx, app, []string{"task", "run", "both"}); err == nil {
		t.Errorf("an interrupted task succeeded:\n%s", stderr.String())
	}

	if slices.Contains(strings.Fields(stdout.String()), "next") {
		t.Errorf("the next step ran after the interrupt:\n%s", stdout.String())
	}
}
