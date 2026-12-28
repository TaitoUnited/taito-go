package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

// invokeWith is invoke with runner.
func invokeWith(t *testing.T, runner *processtest.Runner, config string, args ...string) result {
	t.Helper()

	directory := t.TempDir()

	if err := os.WriteFile(
		filepath.Join(directory, "taito.yaml"),
		[]byte(config),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer

	app := &App{
		Stdin:  strings.NewReader(""),
		Stdout: &stdout,
		Stderr: &stderr,
		Runner: runner,
		Dir:    directory,
	}
	err := run(context.Background(), app, args)

	return result{stdout.String(), stderr.String(), err, runner}
}

const usersConfig = `version: 1
databases:
  app:
    dialect: postgres
    host: db
    name: demo
    user: demo_app
    passwordEnv: TAITO_TEST_APP_PASSWORD
    masterUser: postgres
    masterPasswordEnv: TAITO_TEST_MASTER_PASSWORD
    roles:
      manager: {user: demo, passwordEnv: TAITO_TEST_MANAGER_PASSWORD}
      app: {user: demo_app, passwordEnv: TAITO_TEST_APP_PASSWORD}
      viewer: {user: demo_viewer, connectPasswordEnv: TAITO_TEST_VIEWER_PASSWORD}
  plain:
    dialect: mysql
    host: db
    name: shop
    user: shop
    passwordEnv: TAITO_TEST_APP_PASSWORD
environments:
  dev: {}
`

func TestDatabaseUsersCreatesTheUsersAndGrants(t *testing.T) {
	t.Setenv("TAITO_TEST_MASTER_PASSWORD", "master-password")
	t.Setenv("TAITO_TEST_MANAGER_PASSWORD", "manager-password-of-twenty")
	t.Setenv("TAITO_TEST_APP_PASSWORD", "app-password-of-twenty-chars")

	out := invoke(t, usersConfig, "database", "users", "--env", "dev", "--yes", "app")

	if out.err != nil || len(out.runner.Calls) != 2 {
		t.Fatalf("users: %v: %s", out.err, out.runner.Text())
	}

	if lines := out.runner.Lines(); !strings.Contains(lines[0], "-U postgres") ||
		!strings.Contains(lines[1], "-U demo ") ||
		strings.Contains(lines[1], "CREATE DATABASE") ||
		!strings.Contains(lines[1], "GRANT CONNECT, TEMPORARY ON DATABASE") {
		t.Errorf("commands: %s", out.runner.Text())
	}

	// Outside local a password needs 20 characters.
	t.Setenv("TAITO_TEST_MANAGER_PASSWORD", "short")

	if out := invoke(
		t, usersConfig, "database", "users", "--env", "dev", "--yes", "app",
	); out.err == nil ||
		!strings.Contains(
			out.err.Error(),
			`the password of database user "demo" has 5 characters; give it at least 20`,
		) {
		t.Errorf("short password: %v", out.err)
	}

	// local takes it.
	if out := invoke(t, usersConfig, "database", "users", "--yes", "app"); out.err != nil {
		t.Errorf("local: %v", out.err)
	}

	if out := invoke(t, usersConfig, "database", "users", "--yes", "plain"); out.err == nil ||
		!strings.Contains(
			out.err.Error(),
			`database target "plain" has no users to create or to grant privileges to`,
		) {
		t.Errorf("unmanaged: %v", out.err)
	}
}

func TestDatabaseConnectAsAnotherUser(t *testing.T) {
	t.Setenv("TAITO_TEST_APP_PASSWORD", "app-password")
	t.Setenv("TAITO_TEST_VIEWER_PASSWORD", "viewer-password")

	// The viewer exists already: its connect password applies.
	out := invoke(
		t,
		usersConfig,
		"database",
		"connect",
		"--user",
		"demo_viewer",
		"app",
		"--",
		"-c",
		"SELECT 1",
	)

	if out.err != nil || len(out.runner.Calls) != 1 {
		t.Fatalf("connect: %v", out.err)
	}

	call := out.runner.Calls[0]

	if line := out.runner.Lines()[0]; !strings.Contains(line, "-U demo_viewer -c 'SELECT 1'") ||
		!slices.Contains(call.Secrets, "PGPASSWORD=viewer-password") {
		t.Errorf("connect: %s %v", line, call.Secrets)
	}

	// A user without a role connects without a password.
	out = invoke(t, usersConfig, "database", "connect", "--user", "someone", "app")

	if out.err != nil || len(out.runner.Calls[0].Secrets) != 0 ||
		!strings.Contains(out.runner.Lines()[0], "-U someone") {
		t.Errorf("other user: %v: %s %v", out.err, out.runner.Text(), out.runner.Calls[0].Secrets)
	}

	if out := invoke(t, usersConfig, "database", "connect", "--user", "-h", "app"); out.err == nil {
		t.Error("accepted a user that looks like an option")
	}

	// Without -- the client gets no options.
	if out := invoke(t, usersConfig, "database", "connect", "app", "extra"); out.err == nil {
		t.Error("accepted a second argument")
	}
}

func TestDatabaseLifecycleConnectsAsAnExistingManager(t *testing.T) {
	const config = `version: 1
databases:
  app:
    dialect: postgres
    host: db
    name: demo
    passwordEnv: TAITO_TEST_APP_PASSWORD
    roles:
      default: {user: demo_app}
      manager: {user: demo, connectPasswordEnv: TAITO_TEST_MANAGER_PASSWORD}
environments:
  dev: {}
`

	t.Setenv("TAITO_TEST_APP_PASSWORD", "app-password")
	t.Setenv("TAITO_TEST_MANAGER_PASSWORD", "manager-password")

	// In dev and in local the manager connects with its password; create
	// creates no users.
	for _, args := range [][]string{{"--env", "dev"}, nil} {
		out := invoke(
			t,
			config,
			append(append([]string{"database", "create", "--yes"}, args...), "app")...)

		if out.err != nil || len(out.runner.Calls) != 1 ||
			!strings.Contains(out.runner.Lines()[0], "-U demo ") ||
			!slices.Contains(out.runner.Calls[0].Secrets, "PGPASSWORD=manager-password") {
			t.Errorf("%v: %v: %s", args, out.err, out.runner.Text())
		}
	}
}

func TestLocalRefusesARemoteDatabaseThatDevShares(t *testing.T) {
	const config = `version: 1
databases:
  app: {dialect: postgres, host: db.example.com, name: demo, user: demo}
environments:
  dev: {}
`

	for _, args := range [][]string{{"database", "connect", "app"}, {"database", "connect", "--env", "local", "app"}} {
		out := invoke(t, config, args...)

		if out.err == nil || len(out.runner.Calls) != 0 || !strings.Contains(
			out.err.Error(),
			`database "app" at db.example.com:5432 is remote, which local inherits from the base settings like dev does; `+
				`give local a database of its own under environments.local.databases, or pass --env dev to reach it`,
		) {
			t.Errorf("%q: %v", args, out.err)
		}
	}

	// dev reaches it; so does local when it sets it itself.
	if out := invoke(t, config, "database", "connect", "--env", "dev", "app"); out.err != nil {
		t.Errorf("dev: %v", out.err)
	}

	own := config + "  local:\n    databases:\n      app: {host: db.example.com}\n"

	if out := invoke(t, own, "database", "connect", "app"); out.err != nil {
		t.Errorf("local's own: %v", out.err)
	}
}

func TestDatabaseKillAndStatusOnMySQL(t *testing.T) {
	t.Setenv("TAITO_TEST_APP_PASSWORD", "app-password")

	runner := &processtest.Runner{}
	runner.On("mysql").Returns("7\n9\n").Once()

	out := invokeWith(t, runner, usersConfig, "database", "kill", "--yes", "plain")

	if out.err != nil || len(runner.Calls) != 2 ||
		runner.Calls[1].Arguments[len(runner.Calls[1].Arguments)-1] != "KILL CONNECTION 7; KILL CONNECTION 9" {
		t.Fatalf("kill: %v: %s", out.err, runner.Text())
	}

	plan := invoke(t, usersConfig, "database", "kill", "--plan", "plain")

	if plan.err != nil || !strings.Contains(plan.stdout, "information_schema.PROCESSLIST") ||
		!strings.Contains(plan.stdout, "KILL CONNECTION SESSION_ID") {
		t.Errorf("plan: %v: %s", plan.err, plan.stdout)
	}

	status := invoke(t, usersConfig, "database", "status", "plain")

	if status.err != nil || !strings.Contains(status.runner.Text(), "--table --execute") {
		t.Errorf("status: %v: %s", status.err, status.runner.Text())
	}
}
