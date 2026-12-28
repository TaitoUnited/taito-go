package database

import (
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
)

func testGrants(dialect string) Grants {
	return Grants{
		Dialect: dialect,
		Connection: Connection{
			Host: "db", Port: "5432", Name: "shop",
			Credentials: Credentials{User: "shop", Password: "secret"},
		},
		Manager:     "shop",
		Application: "shop_app",
		Viewer:      "shop_viewer",
	}
}

// statements returns the -c arguments of a psql command.
func statements(command process.Command) []string {
	var all []string

	for i, argument := range command.Arguments {
		if argument == "-c" {
			all = append(all, command.Arguments[i+1])
		}
	}

	return all
}

func granted(t *testing.T, grants Grants, operation string) []string {
	t.Helper()

	command, err := grants.Command(operation)

	if err != nil {
		t.Fatal(err)
	}

	return statements(command)
}

func TestGrantsCreateThePostgresDatabase(t *testing.T) {
	command, err := testGrants("postgres").Command("create")

	if err != nil {
		t.Fatal(err)
	}

	if got := command.String(); !strings.Contains(got, "psql -h db -p 5432 -d postgres -U shop ") {
		t.Errorf("the manager does not create the database: %s", got)
	}

	want := []string{
		`CREATE DATABASE "shop"`,
		`\connect "shop"`,
		`DO $$ BEGIN IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = E'shop_app') THEN ` +
			`RAISE NOTICE 'user % is not on the server: skipped its privileges', E'shop_app'; RETURN; END IF; ` +
			`GRANT CONNECT, TEMPORARY ON DATABASE "shop" TO "shop_app"; ` +
			`GRANT USAGE ON SCHEMA public TO "shop_app"; ` +
			`ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO "shop_app"; ` +
			`ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT USAGE, SELECT ON SEQUENCES TO "shop_app"; ` +
			`ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT EXECUTE ON FUNCTIONS TO "shop_app"; END $$`,
		`DO $$ BEGIN IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = E'shop_viewer') THEN ` +
			`RAISE NOTICE 'user % is not on the server: skipped its privileges', E'shop_viewer'; RETURN; END IF; ` +
			`GRANT CONNECT, TEMPORARY ON DATABASE "shop" TO "shop_viewer"; ` +
			`GRANT USAGE ON SCHEMA public TO "shop_viewer"; ` +
			`ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT SELECT ON TABLES TO "shop_viewer"; END $$`,
	}

	if got := statements(command); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("statements:\n%s", strings.Join(got, "\n"))
	}
}

// TestGrantsRestrictTheDatabase takes the right to connect from everyone
// only after each user has its own.
func TestGrantsRestrictTheDatabase(t *testing.T) {
	grants := testGrants("postgres")
	grants.Restrict, grants.Master = true, "postgres"
	grants.Connect = []string{"shop_app", "shop_default", ""}
	got := granted(t, grants, "recreate")
	want := []string{
		"SELECT pg_terminate_backend(pid)",
		`DROP DATABASE IF EXISTS "shop"`,
		`CREATE DATABASE "shop"`,
		`ALTER DATABASE "shop" SET statement_timeout = '60s'`,
		`\connect "shop"`,
		`GRANT ALL PRIVILEGES ON DATABASE "shop" TO "postgres"; GRANT USAGE, CREATE ON SCHEMA public TO "postgres"; `,
		`TO "shop_app"`,
		`TO "shop_viewer"`,
		`END IF; GRANT CONNECT ON DATABASE "shop" TO "shop_default"; END $$`,
		`REVOKE CONNECT ON DATABASE "shop" FROM PUBLIC`,
		"REVOKE ALL ON SCHEMA public FROM PUBLIC",
	}

	if len(got) != len(want) {
		t.Fatalf("%d statements:\n%s", len(got), strings.Join(got, "\n"))
	}

	for i := range want {
		if !strings.Contains(got[i], want[i]) {
			t.Errorf("statement %d lacks %s: %s", i, want[i], got[i])
		}
	}
}

func TestGrantsOnAnExistingDatabase(t *testing.T) {
	got := strings.Join(granted(t, testGrants("postgres"), "users"), "\n")

	for _, want := range []string{
		`GRANT CONNECT, TEMPORARY ON DATABASE "shop" TO "shop_app"`,
		`GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO "shop_app"`,
		`GRANT SELECT ON ALL TABLES IN SCHEMA public TO "shop_viewer"`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("grants lack %s: %s", want, got)
		}
	}

	if strings.Contains(got, "CREATE DATABASE") || strings.Contains(got, "REVOKE") {
		t.Errorf("grants create or restrict the database: %s", got)
	}
}

// TestGrantsForAManagerThatDoesNotCreate gives the privileges also on what
// the manager creates when another user creates the database.
func TestGrantsForAManagerThatDoesNotCreate(t *testing.T) {
	grants := testGrants("postgres")
	grants.Connection.User = "admin"
	got := granted(t, grants, "create")

	if len(got) != 5 ||
		!strings.Contains(got[2], `GRANT ALL PRIVILEGES ON DATABASE "shop" TO "shop"`) ||
		strings.Contains(got[2], "FOR ROLE") {
		t.Fatalf("statements:\n%s", strings.Join(got, "\n"))
	}

	want := `ELSIF pg_has_role(E'shop', 'USAGE') THEN ` +
		`ALTER DEFAULT PRIVILEGES FOR ROLE "shop" IN SCHEMA public GRANT SELECT ON TABLES TO "shop_viewer"; ELSE`

	if !strings.Contains(got[4], want) {
		t.Errorf("viewer: %s", got[4])
	}
}

func TestGrantsSkipTheUserOfTheConnection(t *testing.T) {
	grants := testGrants("postgres")
	grants.Application, grants.Viewer = "shop", ""

	if !grants.Empty() {
		t.Error("the owner of the database gets privileges")
	}

	grants.Application, grants.Viewer = "reader", "reader"

	if got := granted(t, grants, "create"); len(got) != 3 {
		t.Errorf("a user of two roles: %s", got)
	}
}

func TestGrantsOnMySQL(t *testing.T) {
	grants := testGrants("mysql")
	grants.Connection.Name, grants.Connection.User = "my_shop", "admin"
	grants.Created = []string{"shop", "shop_app"}
	command, err := grants.Command("create")

	if err != nil {
		t.Fatal(err)
	}

	// The user names are literals in which a backslash is no escape. A user
	// that the command before did not create is checked.
	want := "SET SESSION sql_mode = 'NO_BACKSLASH_ESCAPES'; CREATE DATABASE `my_shop`; " +
		"GRANT ALL PRIVILEGES ON `my\\_shop`.* TO 'shop'@'%'; " +
		"GRANT ALL PRIVILEGES ON `my\\_shop`.* TO 'shop_app'@'%'; " +
		"SET @taito_grant = IF(EXISTS (SELECT 1 FROM information_schema.USER_PRIVILEGES " +
		"WHERE GRANTEE = '''shop_viewer''@''%'''), " +
		"'GRANT SELECT ON `my\\_shop`.* TO ''shop_viewer''@''%''', " +
		"'SELECT ''user shop_viewer is not on the server, or may not be seen: " +
		"skipped its privileges'' AS note'); " +
		"PREPARE taito_grant FROM @taito_grant; EXECUTE taito_grant; " +
		"DEALLOCATE PREPARE taito_grant"

	if got := command.Arguments[len(command.Arguments)-1]; got != want ||
		!strings.Contains(command.String(), "-D mysql -u admin") {
		t.Errorf("create: %s", got)
	}

	command, err = grants.Command("recreate")

	if err != nil || !strings.Contains(
		command.Arguments[len(command.Arguments)-1],
		"DROP DATABASE IF EXISTS `my_shop`; CREATE DATABASE `my_shop`; GRANT",
	) {
		t.Errorf("recreate: %v: %s", err, command.String())
	}
}

func TestGrantsRejectUnsafeNames(t *testing.T) {
	for name, change := range map[string]func(*Grants){
		"database":    func(grants *Grants) { grants.Connection.Name = "host=other" },
		"maintenance": func(grants *Grants) { grants.MaintenanceDatabase = "shop" },
		"user":        func(grants *Grants) { grants.Application = "app\x00" },
		"dialect":     func(grants *Grants) { grants.Dialect = "sqlite" },
		"locale":      func(grants *Grants) { grants.Locale = "C' TEMPLATE x" },
	} {
		grants := testGrants("postgres")
		change(&grants)

		if _, err := grants.Command("create"); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}

	// A name cannot end the body of the DO statement.
	grants := testGrants("postgres")
	grants.Application = `a$$; DROP`

	if got := granted(t, grants, "create")[2]; !strings.HasPrefix(got, "DO $taito0$ BEGIN") ||
		!strings.HasSuffix(got, "END $taito0$") {
		t.Errorf("quoting: %s", got)
	}
}

func TestCreateWithALocale(t *testing.T) {
	want := `CREATE DATABASE "shop" ENCODING 'UTF8' ` +
		`LC_COLLATE 'fi_FI.UTF-8' LC_CTYPE 'fi_FI.UTF-8' TEMPLATE template0`
	grants := testGrants("postgres")
	grants.Locale = "fi_FI.UTF-8"

	check := checkPostgresLocale("fi_FI.UTF-8")[1]

	// The check comes first, before anything is dropped.
	for operation, create := range map[string]int{"create": 1, "recreate": 3} {
		if got := granted(t, grants, operation); got[0] != check || got[create] != want {
			t.Errorf("%s with roles: %s", operation, got)
		}
	}

	for _, operation := range []string{"create", "recreate"} {
		command, err := Lifecycle{
			Dialect: "postgres", Operation: operation, Locale: "fi_FI.UTF-8",
		}.Command(grants.Connection)

		if got := statements(command); err != nil || got[0] != check ||
			got[len(got)-1] != want {
			t.Errorf("%s: %v: %s", operation, err, got)
		}
	}
}

// Without a locale nothing is checked, and users creates no database.
func TestNoLocaleCheck(t *testing.T) {
	grants := testGrants("postgres")

	if got := granted(t, grants, "recreate")[0]; strings.Contains(got, "COLLATION") {
		t.Errorf("without a locale: %s", got)
	}

	grants.Locale = "fi_FI.UTF-8"

	if got := granted(t, grants, "users")[0]; strings.Contains(got, "COLLATION") {
		t.Errorf("users: %s", got)
	}
}
