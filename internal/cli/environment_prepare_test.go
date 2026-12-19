package cli

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

const prepareConfig = `version: 1
name: shop
tasks:
  release: {command: [./release]}
  remove: {command: [./remove]}
deployments:
  workflows:
    apply: [{task: release}]
    down: [{task: remove}]
  lifecycle: {apply: apply, down: down, destroy: down}
environments:
  dev:
    secrets:
      manager-password: {file: {path: secrets/dev/manager}, generate: {type: string, length: 24}}
      app-password: {file: {path: secrets/dev/app}, generate: {type: string, length: 24}}
      master-password: {file: {path: secrets/dev/master}}
      api-token: {file: {path: secrets/dev/token}, generate: {type: manual}}
    databases:
      database:
        dialect: postgres
        host: db.example.com
        name: shop_dev
        create: true
        initFile: database/db.sql
        masterUser: admin
        masterPasswordSecret: master-password
        roles:
          manager: {user: shop_dev, passwordSecret: manager-password}
          app: {user: shop_dev_app, passwordSecret: app-password}
      reports:
        dialect: mysql
        host: db.example.com
        name: reports
        user: root
        passwordSecret: master-password
        create: true
      legacy:
        dialect: postgres
        host: db.example.com
        name: old
`

func prepareProject(t *testing.T) string {
	t.Helper()
	t.Setenv("taito_mode", "")

	directory := t.TempDir()

	if resolved, err := filepath.EvalSymlinks(directory); err == nil {
		directory = resolved
	}

	writeFile(t, filepath.Join(directory, "taito.yaml"), prepareConfig)
	writeFile(t, filepath.Join(directory, "secrets", "dev", "master"), "master password 1234")
	writeFile(t, filepath.Join(directory, "secrets", "dev", "token"), "typed before")

	return directory
}

// databaseServer answers the checks of the recording runner: the names in
// existing are databases that the server has.
func databaseServer(existing ...string) func(*processtest.Runner) {
	return func(runner *processtest.Runner) {
		for _, client := range []string{"psql", "mysql"} {
			runner.On(client).Respond = func(command process.Command) string {
				line := strings.Join(command.Arguments, " ")

				for _, name := range existing {
					if strings.Contains(line, "SELECT 1 FROM") &&
						strings.Contains(line, "'"+name+"'") {
						return "1\n"
					}
				}

				return ""
			}
		}
	}
}

func TestEnvironmentApplyPreparesSecretsAndDatabases(t *testing.T) {
	directory := prepareProject(t)
	out := runIn(
		t,
		directory,
		"",
		databaseServer("reports"),
		"environment",
		"apply",
		"--env",
		"dev",
	)

	if out.err != nil {
		t.Fatalf("%v\n%s", out.err, out.stderr)
	}

	// The secrets that had no value have one now; the others are as they
	// were.
	for name, length := range map[string]int{"manager": 24, "app": 24, "token": 12, "master": 20} {
		data, _ := os.ReadFile(filepath.Join(directory, "secrets", "dev", name))

		if len(data) != length {
			t.Errorf("secret %s has %d characters, want %d", name, len(data), length)
		}
	}

	// The secrets come first: the users get the generated passwords. The
	// database that is missing is created with its users and its SQL
	// file, the one that exists is left alone, and the workflow runs last.
	manager, _ := os.ReadFile(filepath.Join(directory, "secrets", "dev", "manager"))
	lines := out.runner.Lines()
	want := []string{
		"SELECT 1 FROM pg_database", // the check, as the administrator
		"psql -h db.example.com -p 5432 -d postgres -U admin -X -v ON_ERROR_STOP=1 -q -f -",
		`CREATE DATABASE "shop_dev"`,
		"database/db.sql",
		"SELECT 1 FROM information_schema.SCHEMATA",
		"./release",
	}

	if len(lines) != len(want) {
		t.Fatalf("%d commands, want %d:\n%s", len(lines), len(want), out.runner.Text())
	}

	for index, part := range want {
		if !strings.Contains(lines[index], part) {
			t.Errorf("command %d lacks %q: %s", index+1, part, lines[index])
		}
	}

	if password, _ := environmentOf(
		out.runner.Calls[2],
		"PGPASSWORD",
	); password != string(
		manager,
	) {
		t.Error("the database was not created with the generated password of the manager")
	}

	if !strings.Contains(out.stderr, `Created database "shop_dev".`) ||
		strings.Contains(out.stderr+out.stdout, string(manager)) {
		t.Errorf("messages:\n%s", out.stderr)
	}

	// Applying again generates nothing, creates nothing, and updates the
	// users of the database that exists now.
	out = runIn(t, directory, "", databaseServer("reports", "shop_dev"),
		"environment", "apply", "--env", "dev")
	again, _ := os.ReadFile(filepath.Join(directory, "secrets", "dev", "manager"))
	text := out.runner.Text()

	if out.err != nil || string(again) != string(manager) ||
		strings.Contains(text, "CREATE DATABASE") ||
		!strings.Contains(text, "GRANT CONNECT, TEMPORARY ON DATABASE") ||
		strings.Contains(out.stderr, "Stored a new value") ||
		!strings.Contains(out.stderr, `Database "shop_dev" exists; created or updated its users.`) {
		t.Errorf("second apply: %v\n%s\n%s", out.err, text, out.stderr)
	}
}

func TestEnvironmentApplySkipsAndPreviews(t *testing.T) {
	directory := prepareProject(t)

	// The options leave the parts out.
	out := runIn(t, directory, "", nil, "environment", "apply", "--env", "dev",
		"--skip-secrets", "--skip-databases")

	if _, err := os.Stat(filepath.Join(directory, "secrets", "dev", "manager")); out.err != nil ||
		err == nil || len(out.runner.Calls) != 1 {
		t.Errorf("skipped: %v\n%s", out.err, out.runner.Text())
	}

	// A dry run tells what it would do, and changes nothing.
	out = runIn(t, directory, "", nil, "environment", "apply", "--env", "dev", "--dry-run")

	for _, want := range []string{
		`Dry run: would generate the values of secrets "app-password", "manager-password"`,
		`Dry run: would create database "shop_dev" unless it exists, and create or update its users.`,
		`Dry run: would create database "reports" unless it exists.`,
	} {
		if out.err != nil || !strings.Contains(out.stderr, want) {
			t.Errorf("dry run lacks %q: %v\n%s", want, out.err, out.stderr)
		}
	}

	if _, err := os.Stat(filepath.Join(directory, "secrets", "dev", "manager")); err == nil ||
		len(out.runner.Calls) != 0 {
		t.Errorf("the dry run changed something:\n%s", out.runner.Text())
	}

	// The plan lists the steps in order, with the options that skip them,
	// and reads nothing.
	out = runIn(t, directory, "", nil, "environment", "apply", "--env", "dev", "--plan")
	order := []string{
		"# Before the workflow, 1: generate the values of the secrets that have none",
		"--skip-secrets",
		"manager-password",
		"string of 24 characters",
		`# Before the workflow, 2: create database "shop_dev" unless it exists, and create or update its users`,
		"--skip-databases",
		"# when it does not exist",
		`CREATE DATABASE "shop_dev"`,
		"# when it exists",
		`# Before the workflow, 3: create database "reports" unless it exists`,
		"# Workflow apply",
		"./release",
	}
	rest := out.stdout

	for _, want := range order {
		_, after, found := strings.Cut(rest, want)

		if out.err != nil || !found {
			t.Fatalf("plan lacks %q in order: %v\n%s", want, out.err, out.stdout)
		}

		rest = after
	}

	if len(out.runner.Calls) != 0 || strings.Contains(out.stdout, "master password") {
		t.Errorf("the plan ran a command or shows a secret:\n%s", out.stdout)
	}

	// The JSON plan has the same steps.
	out = runIn(t, directory, "", nil,
		"environment", "apply", "--env", "dev", "--plan", "--output", "json")

	var plan struct {
		Workflow string
		Before   []struct {
			Kind, Skip, Database string
			Secrets              []struct{ Secret, Method string }
			Create, Update       []struct{ Arguments []string }
		}
	}

	if err := json.Unmarshal([]byte(out.stdout), &plan); err != nil || plan.Workflow != "apply" ||
		len(
			plan.Before,
		) != 3 || plan.Before[0].Kind != "secrets" || len(plan.Before[0].Secrets) != 3 ||
		plan.Before[1].Database != "database" || len(plan.Before[1].Create) != 3 ||
		len(plan.Before[1].Update) != 2 || len(plan.Before[2].Update) != 0 {
		t.Errorf("JSON plan: %v\n%s", err, out.stdout)
	}
}

func TestEnvironmentApplyNeedsAPersonOnlyForWhatIsMissing(t *testing.T) {
	directory := prepareProject(t)

	if err := os.Remove(filepath.Join(directory, "secrets", "dev", "token")); err != nil {
		t.Fatal(err)
	}

	// Without a terminal a missing manual secret stops apply before it
	// stores anything, and the message names the way out.
	out := runIn(t, directory, "", nil, "environment", "apply", "--env", "dev")

	if out.err == nil || !strings.Contains(out.err.Error(), "secret write api-token") ||
		!strings.Contains(out.err.Error(), "--skip-secrets") || len(out.runner.Calls) != 0 {
		t.Errorf("manual secret: %v", out.err)
	}

	if _, err := os.Stat(filepath.Join(directory, "secrets", "dev", "manager")); err == nil {
		t.Error("a secret was stored before the check failed")
	}

	// In a terminal apply asks before it generates and before it creates;
	// a refusal stops it before the workflow.
	previous := stdinIsTerminal
	stdinIsTerminal = func(io.Reader) bool { return true }

	t.Cleanup(func() { stdinIsTerminal = previous })

	out = runIn(t, directory, "n\n", nil, "environment", "apply", "--env", "dev")

	if out.err == nil || len(out.runner.Calls) != 0 ||
		!strings.Contains(
			out.stderr,
			`generate the values of secrets "api-token", "app-password", "manager-password" of dev`,
		) {
		t.Errorf("declined: %v\n%s", out.err, out.stderr)
	}
}

func TestEnvironmentDestroyDropsTheDatabasesOnRequest(t *testing.T) {
	directory := prepareProject(t)
	writeFile(t, filepath.Join(directory, "secrets", "dev", "manager"), "manager password 12345")
	writeFile(t, filepath.Join(directory, "secrets", "dev", "app"), "application password 1")

	// Without --databases nothing is dropped.
	out := runIn(t, directory, "", nil, "environment", "destroy", "--env", "dev", "--yes")

	if out.err != nil || strings.Contains(out.runner.Text(), "DROP") {
		t.Fatalf("destroy: %v\n%s", out.err, out.runner.Text())
	}

	// The confirmation names the databases, and the users need the
	// databases.
	out = runIn(t, directory, "", nil, "environment", "destroy", "--env", "dev", "--databases")

	if out.err == nil || !strings.Contains(out.err.Error(), "--yes") || len(out.runner.Calls) != 0 {
		t.Errorf("unconfirmed: %v", out.err)
	}

	out = runIn(t, directory, "", nil, "environment", "destroy", "--env", "dev", "--database-users")

	if !isUsageError(out.err) {
		t.Errorf("users without databases: %v", out.err)
	}

	// The databases with create go after the workflow, then their users.
	out = runIn(t, directory, "", nil,
		"environment", "destroy", "--env", "dev", "--databases", "--database-users", "--yes")
	lines := out.runner.Lines()
	want := []string{
		"./remove", `DROP DATABASE IF EXISTS "shop_dev"`,
		`'DROP ROLE IF EXISTS "shop_dev_app"' -c 'DROP ROLE IF EXISTS "shop_dev"'`,
		"DROP DATABASE IF EXISTS `reports`",
	}

	if out.err != nil || len(lines) != len(want) {
		t.Fatalf("destroy --databases: %v\n%s", out.err, out.runner.Text())
	}

	for index, part := range want {
		if !strings.Contains(lines[index], part) {
			t.Errorf("command %d lacks %q: %s", index+1, part, lines[index])
		}
	}

	if strings.Contains(out.runner.Text(), `"old"`) ||
		!strings.Contains(out.stderr, `Dropped database "shop_dev".`) {
		t.Errorf("messages:\n%s", out.stderr)
	}

	// The plan has the same commands.
	out = runIn(t, directory, "", nil,
		"environment", "destroy", "--env", "dev", "--databases", "--plan")

	if out.err != nil || !strings.Contains(out.stdout, `DROP DATABASE IF EXISTS "shop_dev"`) ||
		strings.Contains(out.stdout, "DROP ROLE") {
		t.Errorf("plan: %v\n%s", out.err, out.stdout)
	}
}

func TestEnvironmentDownRunsItsWorkflow(t *testing.T) {
	directory := prepareProject(t)

	// Down is a teardown: it needs a confirmation.
	out := runIn(t, directory, "", nil, "environment", "down", "--env", "dev")

	if out.err == nil || !strings.Contains(out.err.Error(), "--yes") || len(out.runner.Calls) != 0 {
		t.Errorf("unconfirmed: %v", out.err)
	}

	// It runs the workflow only: no secrets, no databases.
	out = runIn(t, directory, "", nil, "environment", "down", "--env", "dev", "--yes")

	if lines := out.runner.Lines(); out.err != nil || len(lines) != 1 ||
		!strings.Contains(lines[0], "./remove") {
		t.Errorf("down: %v\n%s", out.err, out.runner.Text())
	}

	out = runIn(t, directory, "", nil, "environment", "down", "--env", "dev", "--secrets")

	if !isUsageError(out.err) {
		t.Errorf("down --secrets: %v", out.err)
	}

	// stop:ENV and down:ENV are environment down, with its confirmation.
	for _, alias := range []string{"stop:dev", "down:dev"} {
		out = runIn(t, directory, "", nil, alias)

		if out.err == nil || !strings.Contains(out.err.Error(), "--yes") ||
			len(out.runner.Calls) != 0 {
			t.Errorf("%s unconfirmed: %v", alias, out.err)
		}

		out = runIn(t, directory, "", nil, alias, "--yes")

		if lines := out.runner.Lines(); out.err != nil || len(lines) != 1 ||
			!strings.Contains(lines[0], "./remove") {
			t.Errorf("%s: %v\n%s", alias, out.err, out.runner.Text())
		}
	}

	// Without a workflow it tells what to configure.
	out = invoke(t, "version: 1\nenvironments: {dev: {}}\n", "environment", "down", "--env", "dev")

	if out.err == nil || !strings.Contains(out.err.Error(), "deployments.lifecycle.down") {
		t.Errorf("no workflow: %v", out.err)
	}
}

func TestDatabaseUsersDrop(t *testing.T) {
	directory := prepareProject(t)
	out := runIn(t, directory, "", nil,
		"database", "users", "--env", "dev", "--drop", "--plan", "database")

	if out.err != nil ||
		!strings.Contains(out.stdout, `-U admin`) ||
		!strings.Contains(out.stdout, `DROP ROLE IF EXISTS "shop_dev_app"`) {
		t.Errorf("plan: %v\n%s", out.err, out.stdout)
	}

	// A database without managed users has none to drop.
	out = runIn(t, directory, "", nil,
		"database", "users", "--env", "dev", "--drop", "--plan", "reports")

	if out.err == nil {
		t.Error("dropped the users of a database without managed users")
	}
}

// A project whose deployments only deploy has no apply workflow; apply
// then prepares the secrets and the databases, and fails only when there
// is nothing to do at all.
func TestEnvironmentApplyWithoutAWorkflow(t *testing.T) {
	directory := prepareProject(t)
	config := strings.Replace(
		prepareConfig,
		"lifecycle: {apply: apply, down: down, destroy: down}",
		"lifecycle: {down: down}",
		1,
	)
	writeFile(t, filepath.Join(directory, "taito.yaml"), config)

	out := runIn(
		t, directory, "", databaseServer("reports"), "environment", "apply", "--env", "dev",
	)
	lines := strings.Join(out.runner.Lines(), "\n")

	if out.err != nil || !strings.Contains(lines, `CREATE DATABASE "shop_dev"`) ||
		strings.Contains(lines, "./release") {
		t.Fatalf("apply without a workflow: %v\n%s\n%s", out.err, out.stderr, lines)
	}

	if _, err := os.Stat(filepath.Join(directory, "secrets", "dev", "manager")); err != nil {
		t.Errorf("the secrets were not generated: %v", err)
	}

	out = runIn(t, directory, "", nil, "environment", "apply", "--env", "dev", "--plan")

	if out.err != nil ||
		!strings.Contains(out.stdout, "No workflow: deployments.lifecycle.apply is not set") {
		t.Errorf("plan: %v\n%s", out.err, out.stdout)
	}

	out = runIn(t, directory, "", nil, "environment", "apply", "--env", "dev",
		"--skip-secrets", "--skip-databases")

	if out.err == nil || !strings.Contains(out.err.Error(), "has nothing to apply in dev") ||
		len(out.runner.Calls) != 0 {
		t.Errorf("nothing to apply: %v", out.err)
	}

	out = runIn(t, directory, "", nil, "environment", "destroy", "--env", "dev", "--yes")

	if out.err == nil ||
		!strings.Contains(out.err.Error(), "configure deployments.lifecycle.destroy") {
		t.Errorf("destroy without a workflow: %v", out.err)
	}
}

// A database without a password setting of its own connects as the
// manager with the password of that role, in every command, not only in
// the ones that create it.
func TestDatabaseCommandsUseThePasswordOfTheManager(t *testing.T) {
	directory := prepareProject(t)
	writeFile(
		t,
		filepath.Join(directory, "secrets", "dev", "manager"),
		"manager password 123456",
	)

	out := runIn(t, directory, "", nil, "database", "status", "--env", "dev", "database")

	if out.err != nil || len(out.runner.Calls) != 1 ||
		!slices.Contains(out.runner.Calls[0].Secrets, "PGPASSWORD=manager password 123456") ||
		!strings.Contains(out.runner.Text(), "-U shop_dev ") {
		t.Errorf("status: %v\n%s", out.err, out.runner.Text())
	}
}
