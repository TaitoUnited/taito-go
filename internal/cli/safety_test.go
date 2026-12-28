package cli

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

// A dry run of destroy names what it would drop and delete, and runs none
// of it.
func TestEnvironmentDestroyDryRunDeletesNothing(t *testing.T) {
	// A destroy workflow of a task: one with a teardown step refuses a dry run.
	config := strings.Replace(environmentFixture, "environments:\n", "secrets:\n"+
		"  jwt: {kubernetes: {name: demo-server, key: JWT}}\n"+
		"environments:\n", 1)
	config = strings.Replace(config, "    destroy: teardown\n", "    destroy: cleanup\n", 1)
	config = strings.Replace(
		config,
		"    teardown:\n",
		"    cleanup:\n      - task: seed\n    teardown:\n",
		1,
	)

	out := invoke(t, config, "environment", "destroy", "--env", "dev",
		"--secrets", "--databases", "--dry-run", "--yes")

	if out.err != nil || !strings.Contains(out.stderr, `Dry run: would`) ||
		!strings.Contains(out.stderr, `"jwt"`) {
		t.Fatalf("dry run: %v\n%s", out.err, out.stderr)
	}

	for _, line := range out.runner.Lines() {
		if strings.Contains(line, "patch secret") || strings.Contains(line, "DROP") ||
			strings.Contains(line, "dropdb") {
			t.Errorf("the dry run ran %s", line)
		}
	}

	if strings.Contains(out.stderr, "Deleted secret") {
		t.Errorf("the dry run deleted a secret:\n%s", out.stderr)
	}
}

// One command runs in one environment: a second selection is refused
// wherever it stands, instead of replacing the first.
func TestASecondEnvironmentIsRefused(t *testing.T) {
	config := environmentFixture + "  prod: {}\n"

	for _, args := range [][]string{
		{"environment", "info", "--env", "dev", "--plan", "--env", "prod"},
		{"environment", "info", "-e", "dev", "--plan", "--env=prod"},
		{"status:dev", "--output", "text", "--plan", "--env", "prod"},
	} {
		out := invoke(t, config, args...)

		if out.err == nil || !strings.Contains(out.err.Error(), "--env") {
			t.Errorf("%v: err = %v\n%s", args, out.err, out.stdout)
		}
	}

	// An address that names local is a selection too: an --env behind an
	// argument does not replace it.
	databases := "version: 1\ndatabases:\n  app: {dialect: postgres, host: localhost, name: demo}\n" +
		"environments:\n  prod:\n    databases:\n      app: {host: prod.example}\n"

	for _, args := range [][]string{
		{"database", "connect:local", "app", "--plan", "--env", "prod"},
		{"db", "connect:local", "--output", "text", "--plan", "--env", "prod"},
		{"db-connect:local", "--plan", "--env=prod"},
	} {
		out := invoke(t, databases, args...)

		if out.err == nil || strings.Contains(out.stdout, "prod.example") {
			t.Errorf("%v: err = %v\n%s", args, out.err, out.stdout)
		}
	}

	// Local by its address runs in local.
	if out := invoke(t, databases, "db", "connect:local", "--plan"); out.err != nil ||
		!strings.Contains(out.stdout, "localhost") {
		t.Errorf("db connect:local: %v\n%s", out.err, out.stdout)
	}

	// The same environment twice is one selection.
	out := invoke(t, config, "environment", "info", "--env", "dev", "--plan", "--env", "dev")

	if out.err != nil {
		t.Errorf("the same environment twice: %v", out.err)
	}
}

func TestDatabaseArgumentsAfterTheSeparatorDoNotPanic(t *testing.T) {
	config := fixtureConfig

	for _, args := range [][]string{
		{"database", "status", "--plan", "--", "main"},
		{"database", "dump", "--plan", "--", "main", "dump.sql"},
	} {
		out := invoke(t, config, args...)

		// dump takes its target and file before --, and options after it.
		if out.err == nil || !strings.Contains(out.err.Error(), "before --") &&
			!strings.Contains(out.err.Error(), "expected database dump TARGET FILE") {
			t.Errorf("%v: err = %v", args, out.err)
		}
	}
}

// An address whose two parts can each be the target of the other has two
// readings, and is refused instead of read by position.
func TestShortAddressWithTwoReadingsIsRefused(t *testing.T) {
	config := "version: 1\ntasks:\n" +
		"  trial-dev: {command: [echo, dev]}\n" +
		"  trial-prod: {command: [echo, prod]}\n" +
		"environments:\n  dev: {}\n  prod: {}\n"

	for _, args := range []string{"trial:dev:prod", "trial:prod:dev"} {
		app := shortApp(t, config)
		got, _, err := app.shortCommand(newRoot(app), strings.Fields(args))

		if err == nil || !strings.Contains(err.Error(), "task run --env prod trial-dev") ||
			!strings.Contains(err.Error(), "task run --env dev trial-prod") {
			t.Errorf("%s: %q, %v", args, got, err)
		}
	}
}

// A workflow plan names the secrets that its tasks get and the secret
// files that destroy deletes, which no process shows.
func TestWorkflowPlanShowsSecretOperations(t *testing.T) {
	config := strings.Replace(environmentFixture, "environments:\n", "secrets:\n"+
		"  token: {file: {path: .secrets/token}}\n"+
		"environments:\n", 1)
	config = strings.Replace(
		config,
		`seed: {command: [printf, "seed data"]}`,
		`seed: {command: [printf, "seed data"], secretRefs: {API_TOKEN: token}, secretFiles: {token.txt: token}}`,
		1,
	)

	out := invoke(t, config, "environment", "apply", "--env", "dev", "--plan", "--skip-secrets")

	if out.err != nil || !strings.Contains(out.stdout, "secret ref API_TOKEN") ||
		!strings.Contains(out.stdout, "secret file token.txt ← token") {
		t.Errorf("apply plan: %v\n%s", out.err, out.stdout)
	}

	// A secret of dev alone: one that local has too is kept.
	config += "    secrets:\n      own: {file: {path: .secrets/own}}\n"
	out = invoke(t, config, "environment", "destroy", "--env", "dev", "--plan", "--secrets")

	if out.err != nil ||
		!strings.Contains(
			out.stdout,
			`After the steps: delete the file .secrets/own of secret "own"`,
		) {
		t.Errorf("destroy plan: %v\n%s\n%s", out.err, out.stdout, out.stderr)
	}
}

// The JSON status of a Helm release leaves out its notes, which are free
// text of the chart.
// A plan of a dry run shows what the dry run does: no deletion.
func TestPlanOfADryRunSkipsWhatTheDryRunSkips(t *testing.T) {
	config := "version: 1\ntasks:\n  clean: {command: [\"true\"]}\n" +
		"deployments:\n  lifecycle: {destroy: destroy}\n" +
		"  workflows:\n    destroy:\n      - {task: clean}\n" +
		"environments:\n  dev:\n    secrets:\n      token: {file: {path: .secrets/dev-token}}\n"

	for _, output := range []string{"text", "json"} {
		out := invoke(t, config, "environment", "destroy", "--env", "dev", "--secrets",
			"--dry-run", "--plan", "--output", output)

		if out.err != nil || strings.Contains(out.stdout, "delete the file") ||
			!strings.Contains(out.stdout, "Dry run: would delete the secrets") {
			t.Errorf("%s plan of a dry run: %v\n%s", output, out.err, out.stdout)
		}

		// Without --dry-run the plan names the deletion.
		out = invoke(t, config, "environment", "destroy", "--env", "dev", "--secrets",
			"--plan", "--output", output)

		if out.err != nil || !strings.Contains(out.stdout, "delete the file .secrets/dev-token") {
			t.Errorf("%s plan: %v\n%s", output, out.err, out.stdout)
		}
	}
}

// An option that changes what a command does changes its plan.
func TestPlansShowTheOptionsOfTheCommand(t *testing.T) {
	config := fixtureConfig + "secrets:\n  token: {kubernetes: {name: app, key: TOKEN}}\n" +
		"  local: {file: {path: .secrets/local}}\n"

	plain := invoke(t, config, "secret", "write", "--env", "dev", "token", "--plan")
	created := invoke(t, config, "secret", "write", "--env", "dev", "token", "--create", "--plan")

	if plain.err != nil || created.err != nil || plain.stdout == created.stdout ||
		strings.Contains(plain.stdout, "get secret") ||
		!strings.Contains(created.stdout, "get secret") ||
		!strings.Contains(created.stdout, "kubectl create") {
		t.Errorf("secret write --create: %v, %v\n%s", plain.err, created.err, created.stdout)
	}

	for _, alias := range []string{"token", "local"} {
		for _, output := range []string{"text", "json"} {
			out := invoke(t, config, "secret", "read", "--env", "dev", alias,
				"--file", "sample", "--plan", "--output", output)

			if out.err != nil || !strings.Contains(out.stdout, "sample") {
				t.Errorf("secret read %s --file as %s: %v\n%s", alias, output, out.err, out.stdout)
			}
		}
	}

	status := invoke(t, config, "kubernetes", "status", "--env", "dev", "--plan")
	all := invoke(t, config, "kubernetes", "status", "--env", "dev", "--all", "--plan")

	if status.err != nil || all.err != nil || status.stdout == all.stdout ||
		!strings.Contains(all.stdout, "ingresses and jobs") {
		t.Errorf("kubernetes status --all: %v, %v\n%s", status.err, all.err, all.stdout)
	}
}

// A variable of taito.yaml does not silently replace the value that the
// caller gives a task in a secretEnv variable.
func TestTaskSecretEnvDoesNotMeetAProjectVariable(t *testing.T) {
	t.Setenv("MODE", "from-the-caller")

	config := "version: 1\nvariables:\n  MODE: from-taito-yaml\n" +
		"tasks:\n  show: {command: [echo], secretEnv: [MODE]}\n"

	for _, args := range [][]string{{"task", "run", "show"}, {"task", "run", "--plan", "show"}} {
		if out := invoke(t, config, args...); out.err == nil ||
			!strings.Contains(out.err.Error(), "MODE is in secretEnv") {
			t.Errorf("%v: %v", args, out.err)
		}
	}

	// Without the variable the task is planned.
	plain := "version: 1\ntasks:\n  show: {command: [echo], secretEnv: [MODE]}\n"

	if out := invoke(t, plain, "task", "run", "--plan", "show"); out.err != nil {
		t.Errorf("task without the variable: %v", out.err)
	}
}

func TestHelmStatusLeavesOutNotes(t *testing.T) {
	status, err := helmStatus([]byte(`{"name":"demo","namespace":"dev","version":3,` +
		`"info":{"status":"deployed","last_deployed":"2026-01-01T00:00:00Z",` +
		`"notes":"password: hunter2","description":"token abc"},` +
		`"config":{"password":"hunter2"},"manifest":"hunter2"}`))

	if err != nil || strings.Contains(string(status), "hunter2") ||
		strings.Contains(string(status), "token abc") ||
		!strings.Contains(string(status), `"status":"deployed"`) ||
		!strings.Contains(string(status), `"last_deployed"`) {
		t.Errorf("status = %s, %v", status, err)
	}
}

// The checklist replaces a checklist only, and is not written through a
// link to another place.
func TestChecklistIsNotWrittenOverAnotherFile(t *testing.T) {
	directory := t.TempDir()
	config := filepath.Join(directory, "taito.yaml")

	if err := os.WriteFile(config, []byte("version: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := writeChecklist(config, nil); err == nil ||
		!strings.Contains(err.Error(), "not a checklist") {
		t.Errorf("over taito.yaml: %v", err)
	}

	if data, _ := os.ReadFile(config); string(data) != "version: 1\n" {
		t.Errorf("taito.yaml is %q", data)
	}

	// Notes with a similar heading are not a checklist.
	notes := filepath.Join(directory, "notes.md")
	text := "# Migration checklist for the database team\n\n- ask about the replica\n"

	if err := os.WriteFile(notes, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := writeChecklist(notes, nil); err == nil {
		t.Error("notes with a similar heading were replaced")
	}

	if data, _ := os.ReadFile(notes); string(data) != text {
		t.Errorf("the notes are %q", data)
	}

	outside := t.TempDir()

	if err := os.Symlink(outside, filepath.Join(directory, ".taito")); err != nil {
		t.Skip(err)
	}

	if err := writeChecklist(
		filepath.Join(directory, ".taito", "tmp", "migration-checklist.md"),
		nil,
	); err == nil ||
		!strings.Contains(err.Error(), "symbolic link") {
		t.Errorf("through a link: %v", err)
	}

	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Error("the checklist was written outside the project")
	}

	// A checklist is written for the owner only, and replaced by the next.
	list := filepath.Join(directory, "list.md")

	for range 2 {
		if err := writeChecklist(list, nil); err != nil {
			t.Fatal(err)
		}
	}

	if info, err := os.Stat(list); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, %v", info.Mode().Perm(), err)
	}
}

// The export asks Git about the files that it writes, not about a name of
// its own.
func TestSecretDirectoryIsCheckedByItsFiles(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip(err)
	}

	repository := t.TempDir()
	app := &App{Runner: process.Exec{}, Stderr: io.Discard}

	if err := app.Runner.Run(
		context.Background(), process.New(repository, "git", "init", "--quiet"), process.IO{},
	); err != nil {
		t.Skip(err)
	}

	// A pattern that ignores one name in the directory only.
	if err := os.WriteFile(
		filepath.Join(repository, ".gitignore"), []byte("/out/secret\n/ignored/\n"), 0o600,
	); err != nil {
		t.Fatal(err)
	}

	err := app.checkSecretDirectory(
		context.Background(), filepath.Join(repository, "out"), []string{"token"})

	if err == nil || !strings.Contains(err.Error(), "does not ignore token") {
		t.Errorf("a file that Git would commit: %v", err)
	}

	if err := app.checkSecretDirectory(
		context.Background(), filepath.Join(repository, "ignored"), []string{"token"},
	); err != nil {
		t.Errorf("an ignored directory: %v", err)
	}

	if err := app.checkSecretDirectory(
		context.Background(), filepath.Join(t.TempDir(), "out"), []string{"token"},
	); err != nil {
		t.Errorf("outside a repository: %v", err)
	}
}

// A task that reverts or rebases the migrations of a remote environment
// runs after a confirmation only.
func TestMigrationRevertTaskAsksInARemoteEnvironment(t *testing.T) {
	config := "version: 1\n" +
		"databases:\n  app: {dialect: postgres, host: localhost, name: demo, migrate: {revert: undo, rebase: undo, deploy: undo}}\n" +
		"tasks:\n  undo: {command: [echo, undo]}\n" +
		"environments:\n  dev: {}\n"

	for _, operation := range []string{"revert", "rebase"} {
		out := invoke(t, config, "database", "migrate", operation, "--env", "dev", "app")

		if out.err == nil || !strings.Contains(out.err.Error(), "--yes") ||
			len(out.runner.Calls) != 0 {
			t.Errorf("%s without --yes: %v, %q", operation, out.err, out.runner.Lines())
		}

		out = invoke(t, config, "database", "migrate", operation, "--env", "dev", "--yes", "app")

		if out.err != nil || len(out.runner.Calls) == 0 {
			t.Errorf("%s with --yes: %v", operation, out.err)
		}

		// Local needs no confirmation.
		if out = invoke(t, config, "database", "migrate", operation, "app"); out.err != nil {
			t.Errorf("%s in local: %v", operation, out.err)
		}
	}

	// Deploy adds changes, and does not ask.
	if out := invoke(
		t,
		config,
		"database",
		"migrate",
		"deploy",
		"--env",
		"dev",
		"app",
	); out.err != nil {
		t.Errorf("deploy: %v", out.err)
	}
}

// -h alone after the target shows the help of the command, where the task
// or Sqitch would otherwise run with it.
func TestMigrationHelpRunsNothing(t *testing.T) {
	config := "version: 1\n" +
		"databases:\n  app: {dialect: postgres, host: localhost, name: demo, migrationsDirectory: database, migrate: {deploy: migrate}}\n" +
		"tasks:\n  migrate: {command: [echo, migrate]}\n" +
		"environments:\n  dev: {}\n"

	for line, action := range map[string]string{
		"database migrate deploy app -h":               "deploy",
		"database migrate deploy --env dev app --help": "deploy",
		"database migrate revert --env dev app -h":     "revert",
		"db deploy -h":             "deploy",
		"db deploy app -h":         "deploy",
		"db deploy:dev -h":         "deploy",
		"db deploy:dev:app --help": "deploy",
	} {
		out := invoke(t, config, strings.Fields(line)...)

		if out.err != nil || len(out.runner.Calls) != 0 || !strings.Contains(
			out.stdout, "Usage: taito-go database migrate "+action+" TARGET [ARG ...]",
		) {
			t.Errorf("%s: %v, ran %q\n%s", line, out.err, out.runner.Lines(), out.stdout)
		}
	}

	// With other arguments, and after --, the task gets it.
	for line, want := range map[string]string{
		"database migrate deploy app -h db":     "echo migrate -h db",
		"database migrate deploy app --to -h":   "echo migrate --to -h",
		"database migrate deploy -- app --help": "echo migrate --help",
	} {
		out := invoke(t, config, strings.Fields(line)...)

		if lines := out.runner.Lines(); out.err != nil || len(lines) != 1 || lines[0] != want {
			t.Errorf("%s: %v, ran %q", line, out.err, lines)
		}
	}
}

// A local compose command that removes containers asks first when the
// shell has selected the Docker engine of another computer.
func TestLocalComposeAsksOnARemoteDockerEngine(t *testing.T) {
	for host, remote := range map[string]bool{
		"ssh://deploy@prod.example":   true,
		"tcp://10.0.0.5:2376":         true,
		"tcp://127.0.0.1:2375":        false,
		"unix:///var/run/docker.sock": false,
		"":                            false,
	} {
		if got := remoteDockerEngine(host) != ""; got != remote {
			t.Errorf("remoteDockerEngine(%q) = %t", host, got)
		}
	}

	t.Setenv("DOCKER_HOST", "ssh://deploy@prod.example")

	out := invoke(t, fixtureConfig, "compose", "down", "--volumes")

	if out.err == nil || !strings.Contains(out.err.Error(), "--yes") || len(out.runner.Calls) != 0 {
		t.Errorf("remote engine: %v, %q", out.err, out.runner.Lines())
	}

	t.Setenv("DOCKER_HOST", "")

	if out = invoke(t, fixtureConfig, "compose", "down", "--volumes"); out.err != nil {
		t.Errorf("local engine: %v", out.err)
	}
}

// With a backend the outputs are read after the backend of the environment
// is selected: the last init may have been another environment's.
func TestTerraformOutputSelectsTheBackendOfTheEnvironment(t *testing.T) {
	// The module upgrades its providers on init: a read does not.
	config := "version: 1\ndeployments:\n  terraform:\n" +
		"    app: {directory: infra, initOptions: [-upgrade], " +
		"backend: {bucket: state, prefix: \"${env.name}\"}}\n" +
		"  workflows:\n    inspect:\n      - terraform: app\n        action: output\n" +
		"  lifecycle: {info: inspect}\nenvironments:\n  dev: {}\n  prod: {}\n"

	out := invoke(t, config, "environment", "info", "--env", "dev")
	lines := out.runner.Lines()

	if out.err != nil || len(lines) != 2 ||
		!strings.Contains(lines[0], "terraform init -reconfigure") ||
		!strings.Contains(lines[0], "-backend-config=prefix=dev") ||
		strings.Contains(lines[0], "-upgrade") ||
		!strings.Contains(lines[1], "terraform output") {
		t.Errorf("text: %v\n%s", out.err, strings.Join(lines, "\n"))
	}

	// As JSON the outputs are decoded: the command succeeds and prints them.
	runner := &processtest.Runner{}
	runner.On("terraform", "output").Stdout = `{"url":{"value":"https://dev.example","sensitive":false}}`

	out = invokeWith(t, runner, config, "environment", "info", "--env", "dev", "--output", "json")
	lines = runner.Lines()

	if out.err != nil || len(lines) != 2 ||
		!strings.Contains(lines[0], "terraform init -reconfigure") ||
		strings.Contains(lines[0], "-upgrade") ||
		!strings.Contains(lines[1], "terraform output -json") ||
		!strings.Contains(out.stdout, "https://dev.example") {
		t.Errorf("json: %v\n%s\n%s", out.err, strings.Join(lines, "\n"), out.stdout)
	}

	for _, args := range [][]string{
		{"environment", "info", "--env", "dev", "--plan"},
		{"environment", "apply", "--env", "dev", "--dry-run", "--plan"},
	} {
		if plan := invoke(t, config, args...); strings.Contains(plan.stdout, "-upgrade") {
			t.Errorf("%v plans an init that upgrades:\n%s", args, plan.stdout)
		}
	}
}
