//go:build integration

package integration

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// migrateScript is a migration tool of the project's own: it applies the
// SQL files of a directory with the connection that taito gives it.
const migrateScript = `#!/bin/sh
set -e
export PGPASSWORD="$TAITO_DATABASE_PASSWORD"
for file in migrations/*.sql; do
  psql -h "$TAITO_DATABASE_HOST" -p "$TAITO_DATABASE_PORT" -U "$TAITO_DATABASE_USER" \
    -d "$TAITO_DATABASE_NAME" -X -q -v ON_ERROR_STOP=1 -f "$PWD/$file"
done
echo "migrated $TAITO_DATABASE_NAME of $TAITO_ENV as $TAITO_DATABASE_USER $*"
`

// TestEnvironmentApplyPreparesSecretsAndDatabases applies, takes down and
// destroys an environment whose database server is a real PostgreSQL:
// apply generates the secrets and creates the database with its users,
// a task migrates it, and destroy drops it.
func TestEnvironmentApplyPreparesSecretsAndDatabases(t *testing.T) {
	t.Parallel()

	network, _ := startBackend(
		t,
		postgresImage,
		[]string{"--env", "POSTGRES_PASSWORD=" + databasePassword},
		nil,
		"pg_isready",
		"--host",
		"127.0.0.1",
		"--username",
		"postgres",
	)

	p := newProject(t, `version: 1
name: shop
tasks:
  migrate:
    command: [./migrate.sh]
  migration-status:
    command: [sh, -c, 'echo "status of $TAITO_DATABASE_NAME; password in arguments: $#"']
  release:
    command: [sh, -c, 'echo "released $TAITO_ENV" > released.txt']
  remove:
    command: [rm, released.txt]
deployments:
  workflows:
    apply: [{task: release}]
    down: [{task: remove}]
    destroy: [{task: remove}]
  lifecycle: {apply: apply, down: down, destroy: destroy}
environments:
  dev:
    secrets:
      master-password: {file: {path: secrets/dev/master}}
      manager-password: {file: {path: secrets/dev/manager}, generate: {type: string, length: 24}}
      app-password: {file: {path: secrets/dev/app}, generate: {type: string, length: 24}}
      session-key: {file: {path: secrets/dev/session}, generate: {type: words}}
    databases:
      database:
        dialect: postgres
        host: backend
        name: shop_dev
        create: true
        initFile: database/init.sql
        masterUser: postgres
        masterPasswordSecret: master-password
        migrate: {deploy: migrate, status: migration-status}
        roles:
          manager: {user: shop_dev, passwordSecret: manager-password}
          app: {user: shop_dev_app, passwordSecret: app-password}
      database-app:
        dialect: postgres
        host: backend
        name: shop_dev
        user: shop_dev_app
        passwordSecret: app-password
`)
	p.write("secrets/dev/master", databasePassword)
	p.write(
		"database/init.sql",
		"CREATE EXTENSION IF NOT EXISTS pgcrypto;\nCREATE TABLE settings (name text PRIMARY KEY);\n",
	)
	p.write(
		"migrations/001-notes.sql",
		"CREATE TABLE IF NOT EXISTS notes (id integer PRIMARY KEY);\n",
	)
	p.write("migrate.sh", migrateScript)

	if err := os.Chmod(filepath.Join(p.root, "migrate.sh"), 0o755); err != nil {
		t.Fatal(err)
	}

	p.tool("psql", postgresImage, network, "PGPASSWORD")

	tables := func() string {
		t.Helper()

		return p.ok(
			"SELECT 'tables=' || coalesce(string_agg(tablename, ',' ORDER BY tablename), '') FROM pg_tables WHERE schemaname = 'public';",
			"database",
			"connect",
			"--env",
			"dev",
			"database-app",
		)
	}

	t.Run("plan and dry run change nothing", func(t *testing.T) {
		plan := p.ok("", "environment", "apply", "--env", "dev", "--plan")

		for _, want := range []string{
			"Before the workflow, 1", "manager-password", "--skip-secrets",
			"Before the workflow, 2", `CREATE DATABASE "shop_dev"`, "--skip-databases",
			"# Workflow apply",
		} {
			if !strings.Contains(plan, want) {
				t.Fatalf("plan lacks %q:\n%s", want, plan)
			}
		}

		out := p.taito("", "environment", "apply", "--env", "dev", "--dry-run")

		if out.code != 0 || !strings.Contains(out.stderr, "would generate the values of secrets") ||
			!strings.Contains(out.stderr, `would create database "shop_dev"`) {
			t.Fatalf("dry run: %d\n%s", out.code, out.stderr)
		}

		if _, err := os.Stat(filepath.Join(p.root, "secrets/dev/manager")); err == nil {
			t.Fatal("the plan or the dry run generated a secret")
		}
	})

	var manager string

	t.Run("apply", func(t *testing.T) {
		out := p.taito("", "environment", "apply", "--env", "dev")

		if out.code != 0 || !strings.Contains(out.stderr, `Created database "shop_dev".`) {
			t.Fatalf("apply: %d\n%s\n%s", out.code, out.stdout, out.stderr)
		}

		manager = p.read("secrets/dev/manager")

		if len(manager) != 24 || len(p.read("secrets/dev/app")) != 24 ||
			strings.Contains(out.stdout+out.stderr, manager) {
			t.Fatalf("generated secrets: %d characters", len(manager))
		}

		info, err := os.Stat(filepath.Join(p.root, "secrets/dev/manager"))

		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("mode of the secret file: %v %v", info.Mode(), err)
		}

		// The application logs in with its generated password, and sees
		// the table of the SQL file that create ran as the manager.
		if got := tables(); !strings.Contains(got, "tables=settings") {
			t.Fatalf("tables after apply: %q", got)
		}

		if got := p.read("released.txt"); got != "released dev\n" {
			t.Fatalf("the workflow: %q", got)
		}
	})

	t.Run("apply again", func(t *testing.T) {
		out := p.taito("", "environment", "apply", "--env", "dev")

		if out.code != 0 ||
			!strings.Contains(
				out.stderr,
				`Database "shop_dev" exists; created or updated its users.`,
			) {
			t.Fatalf("second apply: %d\n%s", out.code, out.stderr)
		}

		if p.read("secrets/dev/manager") != manager {
			t.Fatal("the second apply rotated a secret")
		}

		if got := tables(); !strings.Contains(got, "tables=settings") {
			t.Fatalf("tables after the second apply: %q", got)
		}
	})

	t.Run("migrate with a task", func(t *testing.T) {
		plan := p.ok("", "database", "migrate", "deploy", "--env", "dev", "--plan", "database")

		if !strings.Contains(plan, "TAITO_DATABASE_HOST=backend") ||
			strings.Contains(plan, manager) {
			t.Fatalf("plan: %s", plan)
		}

		out := p.ok("", "database", "migrate", "deploy", "--env", "dev", "database", "now")

		if !strings.Contains(out, "migrated shop_dev of dev as shop_dev now") {
			t.Fatalf("migrate deploy: %q", out)
		}

		// The application may use the table that the manager created.
		if got := tables(); !strings.Contains(got, "tables=notes,settings") {
			t.Fatalf("tables after the migration: %q", got)
		}

		p.ok("INSERT INTO notes VALUES (1);", "database", "connect", "--env", "dev", "database-app")

		if out := p.ok(
			"",
			"database",
			"migrate",
			"status",
			"--env",
			"dev",
			"database",
		); !strings.Contains(
			out,
			"status of shop_dev; password in arguments: 0",
		) {
			t.Fatalf("migrate status: %q", out)
		}

		// An operation without a task and without Sqitch migrations names
		// the setting.
		if out := p.taito(
			"",
			"database",
			"migrate",
			"revert",
			"--env",
			"dev",
			"database",
		); out.code == 0 ||
			!strings.Contains(out.stderr, "migrate.revert") {
			t.Fatalf("migrate revert: %d %s", out.code, out.stderr)
		}
	})

	t.Run("down keeps the environment", func(t *testing.T) {
		if out := p.taito("", "environment", "down", "--env", "dev"); out.code == 0 ||
			!strings.Contains(out.stderr, "--yes") {
			t.Fatalf("down without a confirmation: %d %s", out.code, out.stderr)
		}

		p.ok("", "environment", "down", "--env", "dev", "--yes")

		if _, err := os.Stat(filepath.Join(p.root, "released.txt")); err == nil {
			t.Fatal("down did not run its workflow")
		}

		if got := tables(); !strings.Contains(got, "tables=notes,settings") ||
			p.read("secrets/dev/manager") != manager {
			t.Fatalf("down touched the database or the secrets: %q", got)
		}

		p.ok("", "environment", "apply", "--env", "dev")
	})

	t.Run("destroy", func(t *testing.T) {
		out := p.taito(
			"", "environment", "destroy", "--env", "dev",
			"--databases", "--database-users", "--secrets", "--yes",
		)

		if out.code != 0 || !strings.Contains(out.stderr, `Dropped database "shop_dev".`) {
			t.Fatalf("destroy: %d\n%s\n%s", out.code, out.stdout, out.stderr)
		}

		if _, err := os.Stat(filepath.Join(p.root, "secrets/dev/manager")); err == nil {
			t.Fatal("destroy --secrets left a secret")
		}

		// The database and its users are gone: psql as the administrator.
		p.setenv("PGPASSWORD", databasePassword)

		check := p.command()
		check.Path = filepath.Join(p.tools, "psql")
		check.Args = []string{
			"psql",
			"-h",
			"backend",
			"-U",
			"postgres",
			"-d",
			"postgres",
			"-X",
			"--tuples-only",
			"--no-align",
			"-c",
			"SELECT (SELECT count(*) FROM pg_database WHERE datname = 'shop_dev') || ':' || (SELECT count(*) FROM pg_roles WHERE rolname LIKE 'shop_dev%')",
		}

		if got, err := check.CombinedOutput(); err != nil ||
			strings.TrimSpace(string(got)) != "0:0" {
			t.Fatalf("after destroy: %q %v", got, err)
		}
	})
}

// TestSecretFilesAndExport generates the secrets whose values are files,
// and writes secrets to a directory for a CI/CD job, with the real git.
func TestSecretFilesAndExport(t *testing.T) {
	t.Parallel()

	p := newProject(t, `version: 1
name: shop
secrets:
  api-key: {file: {path: secrets/api-key}, generate: {type: string, length: 32}}
  service-account: {file: {path: secrets/service-account}, generate: {type: file}}
  basic-auth: {file: {path: secrets/basic-auth}, generate: {type: htpasswd}}
  plain-auth: {file: {path: secrets/plain-auth}, generate: {type: htpasswd-plain}}
  signing: {file: {path: secrets/signing}, generate: {type: csrkey, domain: shop.example.com}}
tasks:
  show:
    command: [sh, -c, 'echo "$TAITO_SECRET_FILES" > directory.txt; ls -l "$TAITO_SECRET_FILES" > listing.txt; cat "$TAITO_SECRET_FILES/key.txt" > /dev/null; exit 3']
    secretFiles: {key.txt: api-key}
`)
	p.write("account.json", `{"type": "service_account"}`+"\n")

	t.Run("generate", func(t *testing.T) {
		p.ok("", "secret", "generate", "api-key")
		p.ok("", "secret", "generate", "--from-file", "account.json", "service-account")
		p.ok(
			"alice:wonderland 123\nbob:builder 4567\n",
			"secret",
			"generate",
			"--from-file",
			"-",
			"basic-auth",
		)
		p.ok("carol:plain text 1\n", "secret", "generate", "--from-file", "-", "plain-auth")

		if got := p.read("secrets/service-account"); got != `{"type": "service_account"}`+"\n" {
			t.Fatalf("file secret: %q", got)
		}

		lines := strings.Split(strings.TrimSpace(p.read("secrets/basic-auth")), "\n")

		if len(lines) != 2 || !strings.HasPrefix(lines[0], "alice:$2") ||
			strings.Contains(p.read("secrets/basic-auth"), "wonderland") {
			t.Fatalf("htpasswd secret has %d lines", len(lines))
		}

		if got := p.read(
			"secrets/plain-auth",
		); !strings.Contains(
			got,
			"carol:{PLAIN}plain text 1",
		) {
			t.Fatalf("htpasswd-plain secret: %d characters", len(got))
		}

		// A certificate key with a domain needs no answers: the key is
		// stored, and the request is a file to send.
		p.ok("", "secret", "generate", "signing")

		if key, request := p.read(
			"secrets/signing",
		), p.read(
			"signing.csr",
		); !strings.Contains(
			key,
			"PRIVATE KEY",
		) ||
			!strings.Contains(request, "CERTIFICATE REQUEST") {
			t.Fatal("the certificate key or its request is not PEM")
		}
	})

	t.Run("task secret files", func(t *testing.T) {
		out := p.taito("", "task", "run", "show")

		if out.code != 3 {
			t.Fatalf("exit status %d, want that of the task\n%s", out.code, out.stderr)
		}

		directory := strings.TrimSpace(p.read("directory.txt"))

		if _, err := os.Stat(directory); directory == "" || err == nil {
			t.Fatalf("the directory of the secret files is still there: %q", directory)
		}

		if listing := p.read("listing.txt"); !strings.Contains(listing, "-rw-------") ||
			!strings.Contains(listing, "key.txt") {
			t.Fatalf("listing: %s", listing)
		}
	})

	t.Run("export", func(t *testing.T) {
		directory := filepath.Join(filepath.Dir(p.root), "exported")

		if err := os.Mkdir(directory, 0o755); err != nil {
			t.Fatal(err)
		}

		// A directory that others can read is refused.
		if out := p.taito("", "secret", "export", "--dir", directory, "api-key"); out.code == 0 {
			t.Fatal("exported to a directory that others can read")
		}

		if err := os.Chmod(directory, 0o700); err != nil {
			t.Fatal(err)
		}

		out := p.taito("", "secret", "export", "--dir", directory, "api-key", "basic-auth")
		key := p.read("secrets/api-key")

		if out.code != 0 || strings.Contains(out.stdout+out.stderr, key) {
			t.Fatalf("export: %d\n%s", out.code, out.stderr)
		}

		data, err := os.ReadFile(filepath.Join(directory, "api-key"))
		info, _ := os.Stat(filepath.Join(directory, "api-key"))

		if err != nil || string(data) != key || info.Mode().Perm() != 0o600 {
			t.Fatalf("exported file: %v", err)
		}

		// Inside a Git work tree the directory must be ignored.
		git := func(args ...string) {
			t.Helper()

			cmd := exec.Command("git", args...)
			cmd.Dir = p.root

			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, out)
			}
		}

		git("init", "--quiet")

		inside := filepath.Join(p.root, "tmp", "secrets")

		if err := os.MkdirAll(inside, 0o700); err != nil {
			t.Fatal(err)
		}

		if out := p.taito("", "secret", "export", "--dir", "tmp/secrets", "--all"); out.code == 0 ||
			!strings.Contains(out.stderr, "ignore") {
			t.Fatalf("exported into a Git work tree: %d %s", out.code, out.stderr)
		}

		p.write(".gitignore", "/tmp/\n/secrets/\n")

		out = p.taito("", "secret", "export", "--dir", "tmp/secrets", "--all")

		if out.code != 0 {
			t.Fatalf("export --all: %d\n%s", out.code, out.stderr)
		}

		entries, _ := os.ReadDir(inside)

		// Five secrets, and the list of the files that the export wrote.
		if len(entries) != 6 {
			t.Fatalf("exported %d files, want 6", len(entries))
		}
	})
}

const taskComposeFile = `services:
  tester:
    image: busybox:1.37
    network_mode: none
    environment:
      BASE_URL: http://shop-${TAITO_ENV}.example.com
    secrets: [api-key]
secrets:
  api-key:
    file: ${TAITO_SECRET_FILES}/api-key
`

// TestTaskInAComposeService runs tasks in services of Compose files, with
// docker compose run and exec, and gives one a secret as a file.
func TestTaskInAComposeService(t *testing.T) {
	t.Parallel()

	name := fmt.Sprintf("taito-integration-task-%d", os.Getpid())
	p := newProject(t, `version: 1
name: shop
compose:
  projectName: `+name+`
secrets:
  api-key: {file: {path: secrets/api-key}}
tasks:
  test-api:
    compose:
      service: tester
      files: [compose.test.yaml]
      projectName: `+name+`-test
    command: [sh, -c, 'echo "key=$(cat /run/secrets/api-key) url=$BASE_URL env=$TAITO_ENV suite=$1"; exit 7', test]
    secretFiles: {api-key: api-key}
  in-app:
    compose: {service: app, exec: true}
    command: [sh, -c, 'echo "exec in $(hostname) for $TAITO_ENV"']
  words-in-app:
    compose: {service: app, exec: true}
    command: printf '<%s>'
  words-in-new-app:
    compose: {service: app}
    command: for word in "$@"; do printf '<%s>' "$word"; done
  block-in-app:
    compose: {service: app, exec: true}
    command: |
      echo one
      echo two
  service-command:
    compose: {service: app}
environments:
  dev: {}
`)
	p.write(
		"compose.yaml",
		"services:\n  app:\n    image: busybox:1.37\n    hostname: app-container\n"+
			"    command: [sleep, infinity]\n    network_mode: none\n    stop_signal: SIGKILL\n",
	)
	p.write("compose.test.yaml", taskComposeFile)
	p.write("secrets/api-key", "integration-api-key")
	p.dockerClient()

	t.Cleanup(func() {
		for _, project := range []string{name, name + "-test"} {
			_ = exec.Command("docker", "compose", "--project-name", project, "down", "--volumes", "--timeout", "0").
				Run()
		}
	})

	t.Run("run", func(t *testing.T) {
		plan := p.ok("", "task", "run", "--env", "dev", "--plan", "test-api", "smoke")

		if !strings.Contains(plan, "docker compose") || !strings.Contains(plan, "run --rm") ||
			strings.Contains(plan, "integration-api-key") {
			t.Fatalf("plan: %s", plan)
		}

		out := p.taito("", "task", "run", "--env", "dev", "test-api", "smoke")

		if out.code != 7 {
			t.Fatalf(
				"exit status %d, want that of the task\n%s\n%s",
				out.code,
				out.stdout,
				out.stderr,
			)
		}

		if want := "key=integration-api-key url=http://shop-dev.example.com env=dev suite=smoke"; !strings.Contains(
			out.stdout,
			want,
		) {
			t.Fatalf("output: %q\n%s", out.stdout, out.stderr)
		}

		// The short form of a test of one target runs the same task.
		if out := p.taito("", "test:api:dev", "short"); out.code != 7 ||
			!strings.Contains(out.stdout, "env=dev suite=short") {
			t.Fatalf("test:api:dev: %d %q\n%s", out.code, out.stdout, out.stderr)
		}
	})

	t.Run("exec", func(t *testing.T) {
		p.ok("", "compose", "start", "--detach")

		if out := p.ok(
			"",
			"task",
			"run",
			"in-app",
		); !strings.Contains(
			out,
			"exec in app-container for local",
		) {
			t.Fatalf("exec: %q", out)
		}
	})

	// The shell in the container gets each argument as it was typed, and
	// a command without a place for them refuses them.
	t.Run("arguments", func(t *testing.T) {
		const hostile = "a b;hostname $(hostname) 'q' \"d\" |"

		for _, task := range []string{"words-in-app", "words-in-new-app"} {
			got := p.ok("", "task", "run", task, hostile, "", "date")

			if want := "<" + hostile + "><><date>"; got != want {
				t.Errorf("%s: %q, want %q", task, got, want)
			}
		}

		// A task without a command gives the service the arguments in place
		// of its command, without a shell.
		if got := p.ok("", "task", "run", "service-command", "echo", hostile); got != hostile+"\n" {
			t.Errorf("service-command: %q", got)
		}

		if out := p.taito("", "task", "run", "block-in-app", "hostname"); out.code != 1 ||
			out.stdout != "" || !strings.Contains(out.stderr, "cannot take arguments") {
			t.Errorf("block-in-app: %d %q\n%s", out.code, out.stdout, out.stderr)
		}

		if got := p.ok("", "task", "run", "block-in-app"); got != "one\ntwo\n" {
			t.Errorf("block-in-app: %q", got)
		}
	})
}

// TestEnvironmentApplyCreatesAMySQLDatabase applies and destroys an
// environment whose database is on a real MySQL server, as its root user.
func TestEnvironmentApplyCreatesAMySQLDatabase(t *testing.T) {
	t.Parallel()

	network, _ := startBackend(
		t,
		mysqlImage,
		[]string{"--env", "MYSQL_ROOT_PASSWORD=" + databasePassword},
		nil,
		"mysqladmin",
		"ping",
		"--host",
		"127.0.0.1",
		"--user",
		"root",
		"--password="+databasePassword,
	)

	p := newProject(t, `version: 1
name: shop
tasks:
  release: {command: [touch, released.txt]}
  remove: {command: [rm, -f, released.txt]}
deployments:
  workflows:
    apply: [{task: release}]
    destroy: [{task: remove}]
  lifecycle: {apply: apply, destroy: destroy}
environments:
  dev:
    databases:
      reports:
        dialect: mysql
        host: backend
        name: shop_reports
        user: root
        passwordEnv: REPORTS_PASSWORD
        create: true
        initFile: init.sql
`)
	p.write("init.sql", "CREATE TABLE totals (id integer PRIMARY KEY);\n")
	p.setenv("REPORTS_PASSWORD", databasePassword)
	p.tool("mysql", mysqlImage, network, "MYSQL_PWD")

	tables := func() result {
		return p.taito("SHOW TABLES;", "database", "connect", "--env", "dev", "reports")
	}

	if out := p.taito("", "environment", "apply", "--env", "dev"); out.code != 0 ||
		!strings.Contains(out.stderr, `Created database "shop_reports".`) {
		t.Fatalf("apply: %d\n%s", out.code, out.stderr)
	}

	if out := tables(); out.code != 0 || !strings.Contains(out.stdout, "totals") {
		t.Fatalf("tables after apply: %q %s", out.stdout, out.stderr)
	}

	// The second apply finds the database, and leaves it as it is.
	if out := p.taito("", "environment", "apply", "--env", "dev"); out.code != 0 ||
		strings.Contains(out.stderr, "Created database") {
		t.Fatalf("second apply: %d\n%s", out.code, out.stderr)
	}

	if out := tables(); out.code != 0 || !strings.Contains(out.stdout, "totals") {
		t.Fatalf("tables after the second apply: %q %s", out.stdout, out.stderr)
	}

	p.ok("", "environment", "destroy", "--env", "dev", "--databases", "--yes")

	if out := tables(); out.code == 0 {
		t.Fatal("connected to a dropped database")
	}
}
