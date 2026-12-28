package database

import (
	"io"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
)

func testRoles(dialect string) Roles {
	return Roles{
		Dialect: dialect,
		Admin: Connection{
			Host:        "db",
			Port:        "5432",
			Name:        "shop",
			Credentials: Credentials{User: "admin", Password: "admin-secret"},
		},
		Manager: Credentials{
			User:     "shop",
			Password: "mgr'secret\\",
		},
		Application: Credentials{User: "shop_app", Password: "app-secret"},
		Viewer:      Credentials{User: "shop_viewer", Password: "viewer-secret"},
	}
}

func input(t *testing.T, command process.Command) string {
	t.Helper()

	data, err := io.ReadAll(command.Stdin)

	if err != nil {
		t.Fatal(err)
	}

	return string(data)
}

func TestRolesCreateThePostgresUsers(t *testing.T) {
	roles := testRoles("postgres")
	command, err := roles.Users(true)

	if err != nil {
		t.Fatal(err)
	}

	if got := command.String(); !strings.Contains(got, "psql -h db -p 5432 -d postgres -U admin") ||
		strings.Contains(got, "secret") {
		t.Errorf("command: %s", got)
	}

	sql := input(t, command)

	for _, want := range []string{
		`SELECT E'CREATE ROLE "shop"' WHERE NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = E'shop') \gexec`,
		`ALTER ROLE "shop" WITH LOGIN PASSWORD E'SCRAM-SHA-256$4096:`,
		`' CREATEDB CONNECTION LIMIT 40;`,
		`ALTER ROLE "shop" SET statement_timeout = '10min';`,
		`ALTER ROLE "shop_app" WITH LOGIN PASSWORD E'SCRAM-SHA-256$4096:`,
		`ALTER ROLE "shop_viewer" WITH LOGIN PASSWORD E'SCRAM-SHA-256$4096:`,
		`' CONNECTION LIMIT 20;`,
		"\\set ON_ERROR_STOP 0\nGRANT pg_signal_backend TO \"shop\";",
	} {
		if !strings.Contains(sql, want) {
			t.Errorf("SQL lacks %q:\n%s", want, sql)
		}
	}

	// The statements carry verifiers, never the passwords.
	for _, password := range []string{"mgr", "app-secret", "viewer-secret"} {
		if strings.Contains(sql, password) {
			t.Errorf("SQL contains the password %q:\n%s", password, sql)
		}
	}

	// SASLprep may change a password that is not ASCII, so only the server
	// can derive its verifier, from the password in plain text: refused.
	roles.Application.Password = "äpp-secret"

	if _, err = roles.Users(true); err == nil ||
		!strings.Contains(err.Error(), "outside ASCII") ||
		strings.Contains(err.Error(), "äpp-secret") {
		t.Errorf("a password that is not ASCII: %v", err)
	}

	roles.Application.Password = "app-secret"

	// A plan has no passwords and needs none.
	roles.Manager.Password = ""

	if _, err := roles.Users(true); err == nil {
		t.Error("created a user without a password")
	}

	if command, err := roles.Users(false); err != nil || command.Stdin != nil {
		t.Errorf("plan: %v", err)
	}
}

func TestRolesCreateTheMySQLUsers(t *testing.T) {
	roles := testRoles("mysql")
	roles.Admin.Name = "my_shop"
	users, err := roles.Users(true)

	if err != nil {
		t.Fatal(err)
	}

	sql := input(t, users)

	for _, want := range []string{
		"SET SESSION sql_mode = 'NO_BACKSLASH_ESCAPES';",
		`CREATE USER IF NOT EXISTS 'shop'@'%' IDENTIFIED WITH caching_sha2_password AS '$A$005$`,
		`ALTER USER 'shop_viewer'@'%' IDENTIFIED WITH caching_sha2_password AS '$A$005$`,
		"' WITH MAX_USER_CONNECTIONS 40;",
	} {
		if !strings.Contains(sql, want) {
			t.Errorf("SQL lacks %q:\n%s", want, sql)
		}
	}

	// The statements carry hashes, never the passwords.
	for _, password := range []string{"secret", "IDENTIFIED BY"} {
		if strings.Contains(sql, password) {
			t.Errorf("SQL has %q:\n%s", password, sql)
		}
	}
}

func TestRolesRequireTheConfiguredPasswordLength(t *testing.T) {
	roles := testRoles("mysql")
	roles.PasswordLength = 20

	_, err := roles.Users(true)

	if err == nil ||
		!strings.Contains(
			err.Error(),
			`the password of database user "shop" has 11 characters; give it at least 20`,
		) {
		t.Fatalf("short password: %v", err)
	}

	// A plan reads no passwords.
	if _, err := roles.Users(false); err != nil {
		t.Fatalf("plan: %v", err)
	}
}

func TestRolesRejectUnsafeNames(t *testing.T) {
	for name, change := range map[string]func(*Roles){
		"database":    func(roles *Roles) { roles.Admin.Name = "shop; DROP" },
		"maintenance": func(roles *Roles) { roles.MaintenanceDatabase = "shop" },
		"user":        func(roles *Roles) { roles.Application.User = "app\x00" },
		"dialect":     func(roles *Roles) { roles.Dialect = "sqlite" },
	} {
		roles := testRoles("postgres")
		change(&roles)

		if _, err := roles.Users(false); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// TestRolesQuoteTheNamesOfAPatternEnvironment creates the users and the
// database of names that ${env.name} gives a pattern environment, such as
// pr-a.b-c9: dots and dashes stay inside quoted identifiers and literals.
func TestRolesQuoteTheNamesOfAPatternEnvironment(t *testing.T) {
	roles := testRoles("postgres")
	roles.Admin.Name = "shop_pr-a.b-c9"
	roles.Manager.User, roles.Application.User, roles.Viewer.User = "pr-a.b-c9", "pr-a.b-c9_app", "pr-a.b-c9_viewer"

	users, err := roles.Users(true)

	if err != nil {
		t.Fatal(err)
	}

	creator := roles.Admin
	creator.Credentials = roles.Manager
	create, err := Grants{
		Dialect:     "postgres",
		Connection:  creator,
		Application: roles.Application.User,
	}.Command("create")

	if err != nil {
		t.Fatal(err)
	}

	sql := input(t, users) + "\n" + strings.Join(create.Arguments, "\n")

	for _, want := range []string{
		`SELECT E'CREATE ROLE "pr-a.b-c9_app"' WHERE NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = E'pr-a.b-c9_app') \gexec`,
		`CREATE DATABASE "shop_pr-a.b-c9"`, `\connect "shop_pr-a.b-c9"`,
		`GRANT CONNECT, TEMPORARY ON DATABASE "shop_pr-a.b-c9" TO "pr-a.b-c9_app"`,
	} {
		if !strings.Contains(sql, want) {
			t.Errorf("SQL lacks %q:\n%s", want, sql)
		}
	}

	// A MySQL database name cannot have a dot, which MySQL reads as a path.
	roles.Dialect = "mysql"

	if _, err := roles.Users(false); err == nil ||
		!strings.Contains(err.Error(), `invalid MySQL database name "shop_pr-a.b-c9"`) {
		t.Errorf("mysql: %v", err)
	}
}
