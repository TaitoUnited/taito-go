//go:build integration

package integration

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestPostgresGrantsForUsersThatExist checks the privileges of users that
// Taito does not create, as config migrate writes them: only with a connect
// password, or without any.
func TestPostgresGrantsForUsersThatExist(t *testing.T) {
	t.Parallel()

	network, server := startBackend(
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
databases:
  # As config migrate writes a database: every user exists already.
  orders: &orders
    dialect: postgres
    host: backend
    name: orders
    passwordSecret: manager
    locale: C
    roles:
      manager: {user: orders}
      app: {user: orders_app, connectPasswordSecret: app}
      viewer: {user: orders_viewer, connectPasswordSecret: viewer}
  # Taito manages only the manager.
  managed:
    <<: *orders
    name: managed
    passwordSecret: null
    locale: null
    masterUser: postgres
    masterPasswordSecret: master
    roles:
      manager: {user: orders, passwordSecret: manager}
      app: {user: orders_app, connectPasswordSecret: app}
      viewer: {user: nobody_viewer}
  # Another user than the manager creates the database.
  separate:
    <<: *orders
    name: separate
    user: postgres
    passwordSecret: master
    locale: null
    roles:
      manager: {user: orders, connectPasswordSecret: manager}
      app: {user: orders_app, connectPasswordSecret: app}
  # A manager without the right to grant for the manager of the roles.
  outsider:
    <<: *orders
    name: outsider
    user: creator
    locale: null
    roles:
      manager: {user: orders, connectPasswordSecret: manager}
      app: {user: orders_app, connectPasswordSecret: app}
secrets:
  master: {file: {path: secrets/master}}
  manager: {file: {path: secrets/manager}}
  app: {file: {path: secrets/app}}
  viewer: {file: {path: secrets/viewer}}
`)
	p.write("secrets/master", databasePassword)
	p.write("secrets/manager", "manager-secret")
	p.write("secrets/app", "app-secret")
	p.write("secrets/viewer", "viewer-secret")
	p.tool("psql", postgresImage, network, "PGPASSWORD")

	admin := func(sql string) string {
		t.Helper()

		return docker(t, "exec", server, "psql", "-U", "postgres", "-At", "-v", "ON_ERROR_STOP=1",
			"-c", sql)
	}

	admin("CREATE ROLE orders LOGIN CREATEDB PASSWORD 'manager-secret'")
	admin("CREATE ROLE creator LOGIN CREATEDB PASSWORD 'manager-secret'")
	admin("CREATE ROLE orders_app LOGIN PASSWORD 'app-secret'")
	admin("CREATE ROLE orders_viewer LOGIN PASSWORD 'viewer-secret'")

	as := func(target, user, sql string) result {
		t.Helper()

		return p.taito("", "database", "connect", "--user", user, target, "--",
			"-v", "ON_ERROR_STOP=1", "-c", sql)
	}
	may := func(target, user, sql string) {
		t.Helper()

		if out := as(target, user, sql); out.code != 0 {
			t.Fatalf("%s: %s may not %s: %s", target, user, sql, out.stderr)
		}
	}
	mayNot := func(target, user, sql string) {
		t.Helper()

		if out := as(target, user, sql); out.code == 0 ||
			!strings.Contains(out.stderr, "permission denied") {
			t.Fatalf("%s: %s may %s: %s", target, user, sql, out.stderr)
		}
	}

	t.Run("recreate grants", func(t *testing.T) {
		p.ok("", "database", "create", "--yes", "orders")
		p.ok("", "database", "recreate", "--yes", "orders")
		may("orders", "orders", "CREATE TABLE lines (id serial PRIMARY KEY, body text)")
		may("orders", "orders_app", "INSERT INTO lines (body) VALUES ('first')")
		may("orders", "orders_app", "SELECT * FROM lines")
		may("orders", "orders_viewer", "SELECT * FROM lines")
		mayNot("orders", "orders_viewer", "INSERT INTO lines (body) VALUES ('second')")
		mayNot("orders", "orders_app", "CREATE TABLE more (id integer)")

		got := admin(
			"SELECT datcollate || ' ' || datctype || ' ' || pg_encoding_to_char(encoding) " +
				"FROM pg_database WHERE datname = 'orders'",
		)

		// The locale of the server is en_US.utf8.
		if strings.TrimSpace(got) != "C C UTF8" {
			t.Fatalf("locale: %s", got)
		}
	})

	t.Run("users grants on what exists", func(_ *testing.T) {
		admin("DROP DATABASE orders")
		admin("CREATE DATABASE orders OWNER orders")
		may("orders", "orders", "CREATE TABLE lines (id serial PRIMARY KEY, body text)")
		mayNot("orders", "orders_app", "SELECT * FROM lines")

		// Running it twice changes nothing.
		p.ok("", "database", "users", "--yes", "orders")
		p.ok("", "database", "users", "--yes", "orders")
		may("orders", "orders_app", "INSERT INTO lines (body) VALUES ('first')")
		may("orders", "orders_viewer", "SELECT * FROM lines")
	})

	t.Run("only the manager is managed", func(t *testing.T) {
		for _, operation := range []string{"create", "recreate", "users"} {
			out := p.taito("", "database", operation, "--yes", "managed")

			// The viewer is not on the server.
			if out.code != 0 || !strings.Contains(
				out.stderr, "user nobody_viewer is not on the server: skipped its privileges",
			) {
				t.Fatalf("%s: exit status %d: %s", operation, out.code, out.stderr)
			}
		}

		may("managed", "orders", "CREATE TABLE lines (id serial PRIMARY KEY, body text)")
		may("managed", "orders_app", "INSERT INTO lines (body) VALUES ('first')")

		// Everyone else lost the right to connect.
		if out := p.taito(
			"", "database", "connect", "--user", "orders_viewer", "managed", "--", "-c", "SELECT 1",
		); out.code == 0 {
			t.Fatal("a user without a role may connect")
		}
	})

	t.Run("another user creates the database", func(t *testing.T) {
		p.ok("", "database", "create", "--yes", "separate")
		may("separate", "orders", "CREATE TABLE lines (id serial PRIMARY KEY, body text)")
		may("separate", "orders_app", "INSERT INTO lines (body) VALUES ('first')")

		out := p.taito("", "database", "create", "--yes", "outsider")

		if out.code != 0 || !strings.Contains(
			out.stderr,
			"user orders_app gets no privileges on what the manager orders creates: "+
				"user creator is not a member of the manager and may not grant them",
		) {
			t.Fatalf("outsider: exit status %d: %s", out.code, out.stderr)
		}
	})

	t.Run("commands read only their secrets", func(t *testing.T) {
		for _, secret := range []string{"app", "viewer", "master"} {
			if err := os.Remove(filepath.Join(p.root, "secrets", secret)); err != nil {
				t.Fatal(err)
			}
		}

		p.ok("", "database", "kill", "--yes", "managed")
		p.ok("", "database", "recreate", "--yes", "managed")
		p.ok("", "database", "drop", "--yes", "managed")
		p.ok("", "database", "drop", "--yes", "orders")
	})
}

// TestPostgresLocaleOfTheServer checks that recreate keeps a database when
// the server lacks the locale of the new one. The Alpine image takes any
// name, so the server is the Debian one, which has only en_US.utf8.
func TestPostgresLocaleOfTheServer(t *testing.T) {
	t.Parallel()

	network, server := startBackend(
		t,
		postgresDebianImage,
		[]string{"--env", "POSTGRES_PASSWORD=" + databasePassword},
		nil,
		"pg_isready",
		"--host",
		"127.0.0.1",
		"--username",
		"postgres",
	)

	p := newProject(t, `version: 1
databases:
  orders: &orders
    dialect: postgres
    host: backend
    name: orders
    user: orders
    passwordEnv: ORDERS_PASSWORD
  lacking:
    <<: *orders
    locale: fi_FI.UTF-8
  lacking-roles:
    <<: *orders
    locale: fi_FI.UTF-8
    roles:
      manager: {user: orders}
      app: {user: orders_app}
  spelled:
    <<: *orders
    locale: en_US.UTF-8
`)
	p.setenv("ORDERS_PASSWORD", "manager-secret")
	p.tool("psql", postgresImage, network, "PGPASSWORD")

	admin := func(database, sql string) string {
		t.Helper()

		return strings.TrimSpace(docker(t, "exec", server, "psql", "-U", "postgres", "-At",
			"-v", "ON_ERROR_STOP=1", "-d", database, "-c", sql))
	}

	const collation = "SELECT datcollate FROM pg_database WHERE datname = 'orders'"

	// The user is no superuser, as the manager of a managed server.
	admin("postgres", "CREATE ROLE orders LOGIN CREATEDB PASSWORD 'manager-secret'")
	p.ok("", "database", "create", "--yes", "orders")
	admin("orders", "CREATE TABLE kept (id integer)")

	for _, target := range []string{"lacking", "lacking-roles"} {
		out := p.taito("", "database", "recreate", "--yes", target)

		if out.code == 0 || !strings.Contains(
			out.stderr, "the server cannot create a database with the locale fi_FI.UTF-8",
		) {
			t.Fatalf("%s: exit status %d: %s", target, out.code, out.stderr)
		}

		if got := admin("orders", "SELECT count(*) FROM kept"); got != "0" {
			t.Fatalf("%s: the table has %s rows", target, got)
		}
	}

	// The same locale as that of the server, in another spelling.
	p.ok("", "database", "recreate", "--yes", "spelled")

	if got := admin("postgres", collation); got != "en_US.UTF-8" {
		t.Fatalf("locale: %s", got)
	}

	// The checks leave nothing in the maintenance database.
	if got := admin(
		"postgres", "SELECT count(*) FROM pg_collation WHERE collname = 'taito_locale'",
	); got != "0" {
		t.Fatalf("%s collations are left", got)
	}

	p.ok("", "database", "drop", "--yes", "orders")

	if out := p.taito("", "database", "create", "--yes", "lacking"); out.code == 0 ||
		admin("postgres", collation) != "" {
		t.Fatalf("create: exit status %d: %s", out.code, out.stderr)
	}
}

// TestMySQLGrantsForUsersThatExist checks the same on MySQL and on MariaDB,
// whose users Taito cannot create but can grant to.
func TestMySQLGrantsForUsersThatExist(t *testing.T) {
	t.Parallel()

	for name, image := range map[string]string{"mysql": mysqlImage, "mariadb": mariadbImage} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			client, ping := "mysql", "mysqladmin"

			if name == "mariadb" {
				client, ping = "mariadb", "mariadb-admin"
			}

			network, server := startBackend(
				t,
				image,
				[]string{"--env", "MYSQL_ROOT_PASSWORD=" + databasePassword},
				nil,
				ping,
				"ping",
				"--host",
				"127.0.0.1",
				"--user",
				"root",
				"--password="+databasePassword,
			)
			p := newProject(t, `version: 1
databases:
  orders:
    dialect: mysql
    host: backend
    name: my_orders
    user: root
    passwordEnv: ROOT_PASSWORD
    roles:
      app: {user: orders_app, connectPasswordEnv: APP_PASSWORD}
      viewer: {user: orders_viewer, connectPasswordEnv: VIEWER_PASSWORD}
      manager: {user: nobody_manager}
`)
			p.setenv("ROOT_PASSWORD", databasePassword)
			p.setenv("APP_PASSWORD", "app-secret")
			p.setenv("VIEWER_PASSWORD", "viewer-secret")
			p.tool("mysql", mysqlImage, network, "MYSQL_PWD")

			docker(t, "exec", "--env", "MYSQL_PWD="+databasePassword, server, client,
				"--host", "127.0.0.1", "--user", "root", "--execute",
				"CREATE USER 'orders_app'@'%' IDENTIFIED BY 'app-secret'; "+
					"CREATE USER 'orders_viewer'@'%' IDENTIFIED BY 'viewer-secret'")

			as := func(user, sql string) result {
				t.Helper()

				return p.taito("", "database", "connect", "--user", user, "orders", "--",
					"--execute", sql)
			}

			for _, operation := range []string{"create", "recreate", "users"} {
				out := p.ok("", "database", operation, "--yes", "orders")

				if !strings.Contains(out, "user nobody_manager is not on the server") {
					t.Errorf("%s lacks the note: %s", operation, out)
				}

				if strings.Contains(out, "orders_app") {
					t.Errorf("%s skipped a user: %s", operation, out)
				}
			}

			// MariaDB would create a user that it grants to.
			if out := p.ok("", "database", "connect", "orders", "--", "--execute",
				"SELECT CONCAT('users=', count(*)) FROM mysql.user WHERE user = 'nobody_manager'",
			); !strings.Contains(out, "users=0") {
				t.Errorf("the grant created the user: %s", out)
			}

			for _, step := range []struct {
				user, sql string
				allowed   bool
			}{
				{"orders_app", "CREATE TABLE notes (id integer PRIMARY KEY)", true},
				{"orders_app", "INSERT INTO notes VALUES (1)", true},
				{"orders_viewer", "SELECT * FROM notes", true},
				{"orders_viewer", "INSERT INTO notes VALUES (2)", false},
			} {
				if out := as(step.user, step.sql); (out.code == 0) != step.allowed {
					t.Errorf(
						"%s: %s: exit status %d: %s",
						step.user,
						step.sql,
						out.code,
						out.stderr,
					)
				}
			}
		})
	}
}
