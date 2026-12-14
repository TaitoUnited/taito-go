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

func TestRolesCreateThePostgresDatabase(t *testing.T) {
	roles := testRoles("postgres")
	roles.Master = "postgres"
	command, err := roles.Create()

	if err != nil {
		t.Fatal(err)
	}

	got := command.String()

	if !strings.Contains(got, "psql -h db -p 5432 -d postgres -U shop ") {
		t.Errorf("the manager does not create the database: %s", got)
	}

	var statements []string

	for i, argument := range command.Arguments {
		if argument == "-c" {
			statements = append(statements, command.Arguments[i+1])
		}
	}

	want := []string{
		`CREATE DATABASE "shop"`,
		`ALTER DATABASE "shop" SET statement_timeout = '60s'`,
		`GRANT ALL PRIVILEGES ON DATABASE "shop" TO "postgres", "shop"`,
		`REVOKE CONNECT ON DATABASE "shop" FROM PUBLIC`,
		`GRANT CONNECT, TEMPORARY ON DATABASE "shop" TO "shop_app"`,
		`GRANT CONNECT, TEMPORARY ON DATABASE "shop" TO "shop_viewer"`,
		`\connect shop`,
		`REVOKE ALL ON SCHEMA public FROM PUBLIC`,
		`GRANT USAGE, CREATE ON SCHEMA public TO "postgres", "shop"`,
		`ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT ALL PRIVILEGES ON TABLES TO "postgres", "shop"`,
		`ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT ALL PRIVILEGES ON SEQUENCES TO "postgres", "shop"`,
		`ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT ALL PRIVILEGES ON FUNCTIONS TO "postgres", "shop"`,
		`GRANT USAGE ON SCHEMA public TO "shop_app"`,
		`ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO "shop_app"`,
		`ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT USAGE, SELECT ON SEQUENCES TO "shop_app"`,
		`ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT EXECUTE ON FUNCTIONS TO "shop_app"`,
		`GRANT USAGE ON SCHEMA public TO "shop_viewer"`,
		`ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT SELECT ON TABLES TO "shop_viewer"`,
	}

	if strings.Join(statements, "\n") != strings.Join(want, "\n") {
		t.Errorf("statements:\n%s", strings.Join(statements, "\n"))
	}

	// Only the manager is required, and the administrator is the master.
	roles = Roles{Dialect: "postgres", Admin: roles.Admin, Manager: roles.Manager}

	if command, err = roles.Create(); err != nil ||
		!strings.Contains(command.String(), `TO "admin", "shop"`) ||
		strings.Contains(command.String(), "shop_app") {
		t.Errorf("manager only: %v: %s", err, command.String())
	}
}

func TestRolesCreateTheMySQLUsersAndDatabase(t *testing.T) {
	roles := testRoles("mysql")
	roles.Admin.Name = "my_shop"
	users, err := roles.Users(true)

	if err != nil {
		t.Fatal(err)
	}

	sql := input(t, users)

	for _, want := range []string{
		"SET SESSION sql_mode = 'NO_BACKSLASH_ESCAPES';",
		`CREATE USER IF NOT EXISTS 'shop'@'%' IDENTIFIED BY 'mgr''secret\' WITH MAX_USER_CONNECTIONS 40;`,
		`ALTER USER 'shop_viewer'@'%' IDENTIFIED BY 'viewer-secret';`,
	} {
		if !strings.Contains(sql, want) {
			t.Errorf("SQL lacks %q:\n%s", want, sql)
		}
	}

	create, err := roles.Create()

	if err != nil {
		t.Fatal(err)
	}

	// The user names are literals in which a backslash is no escape.
	want := "SET SESSION sql_mode = 'NO_BACKSLASH_ESCAPES'; CREATE DATABASE `my_shop`; GRANT ALL PRIVILEGES ON `my\\_shop`.* TO 'shop'@'%'; " +
		"GRANT ALL PRIVILEGES ON `my\\_shop`.* TO 'shop_app'@'%'; GRANT SELECT ON `my\\_shop`.* TO 'shop_viewer'@'%'"

	if got := create.Arguments[len(create.Arguments)-1]; got != want ||
		!strings.Contains(create.String(), "-D mysql -u admin") {
		t.Errorf("create: %s", create.String())
	}
}

func TestRolesGrantOnAnExistingDatabase(t *testing.T) {
	roles := testRoles("postgres")
	command, err := roles.Grants()

	if err != nil {
		t.Fatal(err)
	}

	got := command.String()

	for _, want := range []string{
		`-c 'GRANT CONNECT, TEMPORARY ON DATABASE "shop" TO "shop_app"'`,
		`-c 'GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO "shop_app"'`,
		`-c 'GRANT SELECT ON ALL TABLES IN SCHEMA public TO "shop_viewer"'`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("grants lack %s: %s", want, got)
		}
	}

	if strings.Contains(got, "CREATE DATABASE") {
		t.Errorf("grants create the database: %s", got)
	}

	roles = testRoles("mysql")

	if command, err = roles.Grants(); err != nil ||
		strings.Contains(command.String(), "CREATE DATABASE") ||
		!strings.Contains(
			command.Arguments[len(command.Arguments)-1],
			"GRANT SELECT ON `shop`.* TO 'shop_viewer'@'%'",
		) {
		t.Errorf("MySQL grants: %v: %s", err, command.String())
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

		if _, err := roles.Create(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// The managed users and the compatibility scripts create MySQL users and
// grant privileges with the same statements.
func TestRolesMatchTheMySQLProvisioning(t *testing.T) {
	roles := testRoles("mysql")
	roles.Manager.Password = "manager-password-of-20'\\"
	provision := MySQLProvision{
		Connection:  roles.Admin,
		Manager:     roles.Manager,
		Application: roles.Application,
		Viewer:      roles.Viewer,
	}
	users, err := roles.Users(true)

	if err != nil {
		t.Fatal(err)
	}

	create, err := roles.Create()

	if err != nil {
		t.Fatal(err)
	}

	provisioned := provision.defaultSQL(
		roles.managed(),
		"create-users",
	) + provision.defaultSQL(
		roles.managed(),
		"create",
	)
	statements := strings.Split(input(t, users), "\n")
	statements = append(
		statements,
		strings.Split(create.Arguments[len(create.Arguments)-1], "; ")...)

	for _, statement := range statements {
		if statement = strings.TrimSuffix(
			statement,
			";",
		); statement != "" &&
			!strings.Contains(provisioned, statement+";\n") {
			t.Errorf("the provisioning lacks %q:\n%s", statement, provisioned)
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

	create, err := roles.Create()

	if err != nil {
		t.Fatal(err)
	}

	sql := input(t, users) + "\n" + strings.Join(create.Arguments, "\n")

	for _, want := range []string{
		`SELECT E'CREATE ROLE "pr-a.b-c9_app"' WHERE NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = E'pr-a.b-c9_app') \gexec`,
		`CREATE DATABASE "shop_pr-a.b-c9"`, `GRANT ALL PRIVILEGES ON DATABASE "shop_pr-a.b-c9" TO "admin", "pr-a.b-c9"`,
	} {
		if !strings.Contains(sql, want) {
			t.Errorf("SQL lacks %q:\n%s", want, sql)
		}
	}

	// A MySQL database name cannot have a dot, which MySQL reads as a path.
	roles.Dialect = "mysql"

	if _, err := roles.Create(); err == nil ||
		!strings.Contains(err.Error(), `invalid MySQL database name "shop_pr-a.b-c9"`) {
		t.Errorf("mysql: %v", err)
	}
}
