//go:build e2e

package e2e

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestCloudSQLDatabase creates, recreates and drops a database on the
// Cloud SQL instance of the sandbox, where no user is a superuser, with
// the targets of testdata/cloudsql: the privileges of users that Taito does
// not create, the locale, and which secrets a command reads.
func TestCloudSQLDatabase(t *testing.T) {
	box := newSandbox(t)

	directory, err := filepath.Abs(filepath.Join("testdata", "cloudsql"))

	if err != nil {
		t.Fatal(err)
	}

	box.directory = directory

	env := fmt.Sprintf("pr-%d", time.Now().Unix()%100000)
	name := "taito_e2e_" + env
	manager, app, viewer := name+"_mgr", name+"_app", name+"_viewer"

	t.Logf("environment %s, database %s", env, name)

	database := func(operation, target string) (string, error) {
		return box.run(box.binary, "database", operation, "--env", env, "--yes", target)
	}

	// Whatever happens, nothing of the environment is left behind. The
	// database goes first, as its users own it and have privileges in it.
	t.Cleanup(func() {
		for _, args := range [][]string{
			{"database", "drop", "--env", env, "--yes", "managed"},
			{"database", "users", "--drop", "--env", env, "--yes", "managed"},
			{"secret", "remove", "--env", env, "--yes", "db-manager-password"},
			{"secret", "remove", "--env", env, "--yes", "db-app-password"},
			{"secret", "remove", "--env", env, "--yes", "db-viewer-password"},
		} {
			// What is left is checked below: a test that failed early has
			// not created everything.
			if out, err := box.run(box.binary, args...); err != nil {
				t.Logf("%s: %v\n%s", strings.Join(args, " "), err, tail(out, 10))
			}
		}

		for what, list := range map[string][]string{
			"secrets":        {"secrets", "list", "--format=value(name)"},
			"databases":      {"sql", "databases", "list", "--instance", "taito-e2e-pg", "--format=value(name)"},
			"database users": {"sql", "users", "list", "--instance", "taito-e2e-pg", "--format=value(name)"},
		} {
			left, err := box.run("gcloud", list...)

			if err != nil {
				t.Errorf("list the %s: %v\n%s", what, err, tail(left, 10))
			}

			for _, line := range strings.Split(left, "\n") {
				if strings.Contains(line, name) || strings.Contains(line, "taito-e2e-"+env) {
					t.Errorf("the test left %s behind: %s", what, line)
				}
			}
		}
	})

	as := func(user, sql string) (string, error) {
		return box.run(box.binary, "database", "connect", "--env", env, "--user", user,
			"migrated", "--", "-At", "-v", "ON_ERROR_STOP=1", "-c", sql)
	}
	may := func(t *testing.T, user, sql string) string {
		t.Helper()

		out, err := as(user, sql)

		if err != nil {
			t.Fatalf("%s may not %s: %v\n%s", user, sql, err, tail(out, 10))
		}

		return out
	}
	mayNot := func(t *testing.T, user, sql string) {
		t.Helper()

		if out, err := as(user, sql); err == nil || !strings.Contains(out, "permission denied") {
			t.Fatalf("%s may %s: %v\n%s", user, sql, err, tail(out, 10))
		}
	}

	// roles checks what the users of the roles may do with a table that the
	// manager creates.
	roles := func(t *testing.T) {
		t.Helper()

		may(t, manager, "CREATE TABLE lines (id serial PRIMARY KEY, body text)")
		may(t, app, "INSERT INTO lines (body) VALUES ('first')")
		may(t, app, "UPDATE lines SET body = 'changed'")
		mayNot(t, app, "CREATE TABLE more (id integer)")
		mayNot(t, viewer, "INSERT INTO lines (body) VALUES ('second')")

		if out := may(t, viewer, "SELECT 'body=' || body FROM lines"); !strings.Contains(
			out, "body=changed",
		) {
			t.Errorf("the viewer read:\n%s", tail(out, 5))
		}
	}

	// everyone tells whether a user without a role may connect.
	everyone := func(t *testing.T) string {
		t.Helper()

		out := may(t, manager,
			"SELECT 'everyone=' || has_database_privilege('public', current_database(), 'CONNECT')")
		_, after, _ := strings.Cut(out, "everyone=")

		return strings.Fields(after + " ?")[0]
	}

	created := t.Run("create creates the users and closes the database", func(t *testing.T) {
		for _, secret := range []string{
			"db-manager-password", "db-app-password", "db-viewer-password",
		} {
			box.taito("secret", "generate", "--env", env, "--yes", secret)
		}

		if out, err := database("create", "managed"); err != nil {
			t.Fatalf("create: %v\n%s", err, tail(out, 30))
		}

		if out := may(t, manager, "SELECT 'superuser=' || rolsuper FROM pg_roles "+
			"WHERE rolname = current_user"); !strings.Contains(out, "superuser=false") {
			t.Fatalf("the manager is a superuser:\n%s", tail(out, 5))
		}

		roles(t)

		if got := everyone(t); got != "false" {
			t.Errorf("everyone may connect: %s", got)
		}
	})

	if !created {
		return
	}

	t.Run("recreate as the manager grants and closes the database", func(t *testing.T) {
		if out, err := database("recreate", "managed"); err != nil {
			t.Fatalf("recreate: %v\n%s", err, tail(out, 30))
		}

		roles(t)

		if got := everyone(t); got != "false" {
			t.Errorf("everyone may connect: %s", got)
		}
	})

	t.Run("recreate of a migrated project grants", func(t *testing.T) {
		out, err := database("recreate", "migrated")

		if err != nil || strings.Contains(out, "skipped its privileges") {
			t.Fatalf("recreate: %v\n%s", err, tail(out, 30))
		}

		roles(t)

		// Taito does not manage the users, and leaves the others alone.
		if got := everyone(t); got != "true" {
			t.Errorf("everyone may connect: %s", got)
		}

		// What exists already gets the privileges again.
		if out, err := database("users", "migrated"); err != nil {
			t.Fatalf("users: %v\n%s", err, tail(out, 30))
		}
	})

	t.Run("a user that is not on the server is skipped", func(t *testing.T) {
		out, err := database("recreate", "migrated-without-viewer")

		if err != nil || !strings.Contains(
			out, "user "+name+"_nobody is not on the server: skipped its privileges",
		) {
			t.Fatalf("recreate: %v\n%s", err, tail(out, 30))
		}

		may(t, manager, "CREATE TABLE lines (id serial PRIMARY KEY, body text)")
		may(t, app, "INSERT INTO lines (body) VALUES ('first')")
	})

	t.Run("a locale that the server lacks drops nothing", func(t *testing.T) {
		out, err := database("recreate", "unknown-locale")

		if err == nil || !strings.Contains(
			out, "the server cannot create a database with the locale xx_XX.UTF-8",
		) {
			t.Fatalf("recreate: %v\n%s", err, tail(out, 30))
		}

		if out := may(t, app, "SELECT 'body=' || body FROM lines"); !strings.Contains(
			out, "body=first",
		) {
			t.Errorf("the table after the check:\n%s", tail(out, 5))
		}
	})

	t.Run("the locale sets the collation", func(t *testing.T) {
		out, err := database("recreate", "finnish")

		if err != nil || strings.Contains(out, "is not checked") {
			t.Fatalf("recreate: %v\n%s", err, tail(out, 30))
		}

		const query = "SELECT 'locale=' || datcollate || ' ' || datctype || ' ' || " +
			"pg_encoding_to_char(encoding) FROM pg_database WHERE datname = current_database()"

		if out := may(t, manager, query); !strings.Contains(
			out, "locale=fi_FI.UTF-8 fi_FI.UTF-8 UTF8",
		) {
			t.Errorf("the database has:\n%s", tail(out, 5))
		}

		// Finnish sorts ä after z, where the default locale has it by a.
		if out := may(t, manager, "SELECT 'sorted=' || string_agg(v, '' ORDER BY v) "+
			"FROM (VALUES ('ä'), ('z'), ('a')) AS t(v)"); !strings.Contains(out, "sorted=azä") {
			t.Errorf("the collation:\n%s", tail(out, 5))
		}

		roles(t)
	})

	t.Run("drop reads only the password of the manager", func(t *testing.T) {
		for _, secret := range []string{"db-app-password", "db-viewer-password"} {
			box.taito("secret", "remove", "--env", env, "--yes", secret)
		}

		// The other commands of managed users need the administrator.
		if out, err := database("users", "managed-without-master"); err == nil {
			t.Fatalf("users ran without the passwords:\n%s", tail(out, 10))
		}

		if out, err := database("drop", "managed-without-master"); err != nil {
			t.Fatalf("drop: %v\n%s", err, tail(out, 30))
		}

		if databases := box.tool("gcloud", "sql", "databases", "list", "--instance",
			"taito-e2e-pg", "--format=value(name)"); strings.Contains(databases, name) {
			t.Errorf("drop left the database: %s", databases)
		}
	})
}
