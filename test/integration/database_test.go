//go:build integration

package integration

import (
	"slices"
	"strings"
	"testing"
	"time"
)

const databasePassword = "integration-secret"

// sqitchVariables are the variables that the sqitch program gets from
// taito and from the tests.
var sqitchVariables = []string{"SQITCH_PASSWORD", "SQITCH_FULLNAME", "SQITCH_EMAIL", "TZ"}

func sqitchProject(p *project, engine string) {
	p.write("migrations/sqitch.conf", "[core]\n\tengine = "+engine+"\n")
	p.write("migrations/sqitch.plan", "%syntax-version=1.0.0\n%project=demo\n\n")
	p.setenv("SQITCH_FULLNAME", "Integration Test")
	p.setenv("SQITCH_EMAIL", "integration@example.com")
	p.setenv("TZ", "UTC")
}

func TestPostgresDatabaseCommands(t *testing.T) {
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
  app:
    dialect: postgres
    host: backend
    name: demo
    user: postgres
    passwordEnv: DEMO_DATABASE_PASSWORD
    migrationsDirectory: migrations
  # A database with managed users, as its application, manager and viewer.
  orders: &orders
    dialect: postgres
    host: backend
    name: orders
    user: orders_app
    passwordEnv: ORDERS_APP_PASSWORD
    masterUser: postgres
    masterPasswordEnv: DEMO_DATABASE_PASSWORD
    roles:
      manager: {user: orders, passwordEnv: ORDERS_MANAGER_PASSWORD}
      app: {user: orders_app, passwordEnv: ORDERS_APP_PASSWORD}
      viewer: {user: orders_viewer, passwordEnv: ORDERS_VIEWER_PASSWORD}
  orders-manager:
    <<: *orders
    user: orders
    passwordEnv: ORDERS_MANAGER_PASSWORD
  orders-viewer:
    <<: *orders
    user: orders_viewer
    passwordEnv: ORDERS_VIEWER_PASSWORD
`)
	p.setenv("DEMO_DATABASE_PASSWORD", databasePassword)
	p.setenv("ORDERS_MANAGER_PASSWORD", "manager's \\ secret")
	p.setenv("ORDERS_APP_PASSWORD", "app-secret")
	p.setenv("ORDERS_VIEWER_PASSWORD", "viewer-secret")

	for _, client := range []string{"psql", "pg_dump", "pg_restore"} {
		p.tool(client, postgresImage, network, "PGPASSWORD")
	}

	p.tool("sqitch", sqitchImage, network, sqitchVariables...)

	query := func(sql string) string {
		t.Helper()

		return p.ok(sql, "database", "connect", "app")
	}

	t.Run("create and import", func(t *testing.T) {
		p.ok("", "database", "create", "--yes", "app")
		p.write(
			"seed.sql",
			"CREATE TABLE notes (id integer PRIMARY KEY, body text);\nINSERT INTO notes VALUES (1, 'first'), (2, 'second');\n",
		)
		p.ok("", "database", "import", "app", "seed.sql")

		got := query("SELECT 'notes=' || count(*) FROM notes;")

		if !strings.Contains(got, "notes=2") {
			t.Fatalf("notes after import: %q", got)
		}
	})

	t.Run("import stops at the first error", func(t *testing.T) {
		p.write(
			"broken.sql",
			"INSERT INTO notes VALUES (3, 'third');\nINSERT INTO missing VALUES (1);\nINSERT INTO notes VALUES (4, 'fourth');\n",
		)

		out := p.taito("", "database", "import", "--single-transaction", "app", "broken.sql")

		if out.code == 0 {
			t.Fatalf("import of a broken file succeeded: %s", out.stderr)
		}

		got := query("SELECT 'notes=' || count(*) FROM notes;")

		if !strings.Contains(got, "notes=2") {
			t.Fatalf("notes after a rolled back import: %q", got)
		}
	})

	t.Run("status", func(t *testing.T) {
		out := p.ok("", "database", "status", "app")

		if !strings.Contains(out, "usename") || !strings.Contains(out, "postgres") {
			t.Fatalf("status: %q", out)
		}
	})

	t.Run("dump, recreate and import", func(t *testing.T) {
		p.ok("", "database", "dump", "app", "backup.sql")

		if dump := p.read("backup.sql"); !strings.Contains(dump, "CREATE TABLE public.notes") {
			t.Fatalf("dump lacks the table:\n%s", dump)
		}

		p.ok("", "database", "recreate", "--yes", "app")

		if got := query(
			"SELECT 'tables=' || count(*) FROM information_schema.tables WHERE table_name = 'notes';",
		); !strings.Contains(
			got,
			"tables=0",
		) {
			t.Fatalf("tables after recreate: %q", got)
		}

		p.ok("", "database", "import", "app", "backup.sql")

		if got := query("SELECT body FROM notes WHERE id = 2;"); !strings.Contains(got, "second") {
			t.Fatalf("row after import of the dump: %q", got)
		}
	})

	t.Run("restore", func(t *testing.T) {
		// A custom-format archive, written with the same pg_dump.
		archive := docker(
			t,
			"exec",
			"--env",
			"PGPASSWORD="+databasePassword,
			server,
			"sh",
			"-c",
			"pg_dump --host 127.0.0.1 --username postgres --format=custom demo | base64 -w0",
		)
		p.write("archive.b64", archive)
		docker(t, "run", "--rm", "--volume", p.root+":"+p.root, "--workdir", p.root, postgresImage,
			"sh", "-c", "base64 -d archive.b64 > backup.dump && chmod 644 backup.dump")

		p.ok("", "database", "recreate", "--yes", "app")
		p.ok("", "database", "restore", "app", "backup.dump")

		got := query("SELECT 'notes=' || count(*) FROM notes;")

		if !strings.Contains(got, "notes=2") {
			t.Fatalf("notes after restore: %q", got)
		}
	})

	t.Run("managed users", func(t *testing.T) {
		as := func(target, sql string) result {
			t.Helper()

			return p.taito(sql, "database", "connect", target)
		}
		must := func(target, sql string) string {
			t.Helper()

			out := as(target, sql)

			if out.code != 0 || strings.Contains(out.stderr, "ERROR") {
				t.Fatalf("%s: %s: %s", target, sql, out.stderr)
			}

			return out.stdout
		}
		privileges := func() {
			t.Helper()

			// The manager owns the schema; the application writes to what
			// the manager creates, and the viewer reads it.
			must("orders-manager", "CREATE TABLE lines (id serial PRIMARY KEY, body text);")
			must("orders", "INSERT INTO lines (body) VALUES ('first');")

			got := must("orders-viewer", "SELECT 'lines=' || count(*) FROM lines;")

			if !strings.Contains(got, "lines=1") {
				t.Fatalf("viewer: %q", got)
			}

			for target, sql := range map[string]string{
				"orders":        "CREATE TABLE more (id integer);",
				"orders-viewer": "INSERT INTO lines (body) VALUES ('second');",
			} {
				// psql reports a failed statement of its input, and goes on.
				if out := as(target, sql); !strings.Contains(out.stderr, "permission denied") {
					t.Fatalf("%s may %s: %s", target, sql, out.stderr)
				}
			}
		}

		// The master user creates the users, and the manager the database.
		p.ok("", "database", "create", "--yes", "orders")
		privileges()

		if out := p.taito("", "database", "create", "--yes", "orders"); out.code == 0 {
			t.Fatal("created a database that exists")
		}

		// The manager recreates the database, and the privileges are
		// granted anew.
		p.ok("", "database", "recreate", "--yes", "orders")
		privileges()

		// The server stores the verifiers that taito computed, and the
		// users log in with their passwords, as privileges() did.
		if got := query(
			"SELECT string_agg(rolname, ',' ORDER BY rolname) FROM pg_authid WHERE rolpassword LIKE 'SCRAM-SHA-256$4096:%' AND rolname LIKE 'orders%';",
		); !strings.Contains(
			got,
			"orders,orders_app,orders_viewer",
		) {
			t.Fatalf("verifiers: %q", got)
		}

		// users gives the users their new passwords and grants again.
		rotated := *p
		rotated.environment = append(
			slices.Clone(p.environment),
			"ORDERS_APP_PASSWORD=rotated-app-secret",
		)
		rotated.ok("", "database", "users", "--yes", "orders")

		out := rotated.taito("SELECT 'rotated';", "database", "connect", "orders")

		if out.code != 0 || !strings.Contains(out.stdout, "rotated") {
			t.Fatalf("connect with the rotated password: %s", out.stderr)
		}

		if out := as("orders", "SELECT 1;"); out.code == 0 {
			t.Fatal("connected with the password before the rotation")
		}

		rotated.ok("", "database", "users", "--yes", "orders")
		p.ok("", "database", "users", "--yes", "orders")

		// connect --user takes the password setting of the role.
		if out := p.taito(
			"SELECT 'viewer=' || current_user;", "database", "connect", "--user", "orders_viewer",
			"orders",
		); out.code != 0 || !strings.Contains(out.stdout, "viewer=orders_viewer") {
			t.Fatalf("connect --user: %s %s", out.stdout, out.stderr)
		}

		if out := p.ok(
			"", "database", "connect", "orders", "--", "-c", "SELECT 'option=' || 1",
		); !strings.Contains(out, "option=1") {
			t.Fatalf("client options: %q", out)
		}

		p.ok("", "database", "kill", "--yes", "orders")
		p.ok("", "database", "drop", "--yes", "orders")

		if out := as("orders", "SELECT 1;"); out.code == 0 {
			t.Fatal("connected to a dropped database")
		}
	})

	t.Run("migrations", func(t *testing.T) {
		sqitchProject(p, "pg")
		p.ok("", "database", "migrate", "add", "app", "users", "-n", "Add users")
		p.write(
			"migrations/deploy/users.sql",
			"BEGIN;\nCREATE TABLE users (id integer PRIMARY KEY);\nCOMMIT;\n",
		)
		p.write("migrations/revert/users.sql", "BEGIN;\nDROP TABLE users;\nCOMMIT;\n")
		p.write("migrations/verify/users.sql", "SELECT id FROM users WHERE false;\n")

		p.ok("", "database", "migrate", "deploy", "app", "--verify")

		if got := query(
			"SELECT 'tables=' || count(*) FROM information_schema.tables WHERE table_name = 'users';",
		); !strings.Contains(
			got,
			"tables=1",
		) {
			t.Fatalf("users table after deploy: %q", got)
		}

		if out := p.ok("", "database", "migrate", "log", "app"); !strings.Contains(out, "users") {
			t.Fatalf("log: %q", out)
		}

		p.ok("", "database", "migrate", "revert", "app", "-y")

		if got := query(
			"SELECT 'tables=' || count(*) FROM information_schema.tables WHERE table_name = 'users';",
		); !strings.Contains(
			got,
			"tables=0",
		) {
			t.Fatalf("users table after revert: %q", got)
		}
	})

	t.Run("a wrong password fails", func(t *testing.T) {
		wrong := *p
		wrong.environment = []string{"DEMO_DATABASE_PASSWORD=wrong"}

		out := wrong.taito("", "database", "status", "app")

		if out.code == 0 || strings.Contains(out.stdout+out.stderr, databasePassword) {
			t.Fatalf("status with a wrong password: exit status %d\n%s", out.code, out.stderr)
		}
	})

	t.Run("kill and drop", func(t *testing.T) {
		p.ok("", "database", "kill", "--yes", "app")
		p.ok("", "database", "drop", "--yes", "app")

		if out := p.taito("", "database", "status", "app"); out.code == 0 {
			t.Fatal("status of a dropped database succeeded")
		}
	})
}

func TestMySQLDatabaseCommands(t *testing.T) {
	t.Parallel()

	network, server := startBackend(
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
databases:
  shop:
    dialect: mysql
    host: backend
    name: shop
    user: root
    passwordEnv: SHOP_DATABASE_PASSWORD
    migrationsDirectory: migrations
  # A database with managed users, as its application and viewer. The user
  # of the application is not created yet, so root creates the users.
  orders: &orders
    dialect: mysql
    host: backend
    name: my_orders
    user: orders_app
    passwordEnv: ORDERS_APP_PASSWORD
    masterUser: root
    masterPasswordEnv: SHOP_DATABASE_PASSWORD
    roles:
      manager: {user: orders, passwordEnv: ORDERS_MANAGER_PASSWORD}
      app: {user: orders_app, passwordEnv: ORDERS_APP_PASSWORD}
      viewer: {user: orders_viewer, passwordEnv: ORDERS_VIEWER_PASSWORD}
  orders-viewer:
    <<: *orders
    user: orders_viewer
    passwordEnv: ORDERS_VIEWER_PASSWORD
`)
	p.setenv("SHOP_DATABASE_PASSWORD", databasePassword)
	p.setenv("ORDERS_MANAGER_PASSWORD", "manager's \\ secret")
	p.setenv("ORDERS_APP_PASSWORD", "app-secret")
	p.setenv("ORDERS_VIEWER_PASSWORD", "viewer-secret")

	for _, client := range []string{"mysql", "mysqldump"} {
		p.tool(client, mysqlImage, network, "MYSQL_PWD")
	}

	p.tool("sqitch", sqitchImage, network, sqitchVariables...)

	query := func(sql string) string {
		t.Helper()

		return p.ok(sql, "database", "connect", "shop")
	}

	t.Run("drop and create", func(t *testing.T) {
		p.ok("", "database", "recreate", "--yes", "shop")
		p.ok("", "database", "drop", "--yes", "shop")

		if out := p.taito("SELECT 1;", "database", "connect", "shop"); out.code == 0 {
			t.Fatal("connected to a dropped database")
		}

		p.ok("", "database", "create", "--yes", "shop")
		p.ok("SELECT 1;", "database", "connect", "shop")
	})

	t.Run("managed users", func(t *testing.T) {
		privileges := func() {
			t.Helper()

			p.ok(
				"CREATE TABLE `lines` (id integer PRIMARY KEY, body text); INSERT INTO `lines` VALUES (1, 'first');",
				"database",
				"connect",
				"orders",
			)

			got := p.ok(
				"SELECT CONCAT('lines=', count(*)) FROM `lines`;", "database", "connect",
				"orders-viewer",
			)

			if !strings.Contains(got, "lines=1") {
				t.Fatalf("viewer: %q", got)
			}

			out := p.taito(
				"INSERT INTO `lines` VALUES (2, 'second');", "database", "connect", "orders-viewer",
			)

			if out.code == 0 {
				t.Fatal("the viewer may write")
			}
		}

		p.ok("", "database", "create", "--yes", "orders")
		privileges()

		// The manager drops and creates the database, and the privileges
		// on it stay.
		p.ok("", "database", "recreate", "--yes", "orders")
		privileges()
		p.ok("", "database", "drop", "--yes", "orders")
	})

	t.Run("recreate and import", func(t *testing.T) {
		p.ok("", "database", "recreate", "--yes", "shop")
		p.write(
			"seed.sql",
			"CREATE TABLE notes (id integer PRIMARY KEY, body text);\nINSERT INTO notes VALUES (1, 'first'), (2, 'second');\n",
		)
		p.ok("", "database", "import", "shop", "seed.sql")

		got := query("SELECT CONCAT('notes=', count(*)) FROM notes;")

		if !strings.Contains(got, "notes=2") {
			t.Fatalf("notes after import: %q", got)
		}
	})

	t.Run("import stops at the first error", func(t *testing.T) {
		p.write(
			"broken.sql",
			"INSERT INTO notes VALUES (3, 'third');\nINSERT INTO missing VALUES (1);\nINSERT INTO notes VALUES (4, 'fourth');\n",
		)

		if out := p.taito("", "database", "import", "shop", "broken.sql"); out.code == 0 {
			t.Fatalf("import of a broken file succeeded: %s", out.stderr)
		}

		// MySQL has no rollback here: the statement before the error stays.
		got := query("SELECT CONCAT('notes=', count(*)) FROM notes;")

		if !strings.Contains(got, "notes=3") {
			t.Fatalf("notes after a failed import: %q", got)
		}

		p.ok("DELETE FROM notes WHERE id = 3;", "database", "connect", "shop")
	})

	t.Run("dump, recreate and import", func(t *testing.T) {
		p.ok("", "database", "dump", "shop", "backup.sql")

		if dump := p.read("backup.sql"); !strings.Contains(dump, "CREATE TABLE `notes`") {
			t.Fatalf("dump lacks the table:\n%s", dump)
		}

		p.ok("", "database", "recreate", "--yes", "shop")
		p.ok("", "database", "import", "shop", "backup.sql")

		if got := query("SELECT body FROM notes WHERE id = 2;"); !strings.Contains(got, "second") {
			t.Fatalf("row after import of the dump: %q", got)
		}
	})

	t.Run("status and kill", func(t *testing.T) {
		// A session that sleeps in the database until it is killed.
		docker(t, "exec", "--detach", "--env", "MYSQL_PWD="+databasePassword, server,
			"mysql", "--user", "root", "--database", "shop", "--execute", "SELECT SLEEP(300)")

		sleeping := func() bool {
			t.Helper()

			return strings.Contains(p.ok("", "database", "status", "shop"), "User sleep")
		}

		for deadline := time.Now().Add(30 * time.Second); !sleeping(); {
			if time.Now().After(deadline) {
				t.Fatalf(
					"status lacks the sleeping session: %s",
					p.ok("", "database", "status", "shop"),
				)
			}

			time.Sleep(200 * time.Millisecond)
		}

		out := p.taito("", "database", "kill", "--yes", "shop")

		if out.code != 0 || !strings.Contains(out.stderr, "Ending 1 sessions") {
			t.Fatalf("kill: %s", out.stderr)
		}

		if sleeping() {
			t.Fatal("the session lives after kill")
		}
	})

	t.Run("migrations", func(t *testing.T) {
		sqitchProject(p, "mysql")
		p.ok("", "database", "migrate", "add", "shop", "users", "-n", "Add users")
		p.write("migrations/deploy/users.sql", "CREATE TABLE users (id integer PRIMARY KEY);\n")
		p.write("migrations/revert/users.sql", "DROP TABLE users;\n")

		p.ok("", "database", "migrate", "deploy", "shop")

		if got := query(
			"SELECT CONCAT('tables=', count(*)) FROM information_schema.tables WHERE table_schema = 'shop' AND table_name = 'users';",
		); !strings.Contains(
			got,
			"tables=1",
		) {
			t.Fatalf("users table after deploy: %q", got)
		}

		p.ok("", "database", "migrate", "revert", "shop", "-y")
	})
}
