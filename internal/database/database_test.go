package database

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

func connection() Connection {
	return Connection{
		Host: "127.0.0.1", Port: "5432", Name: "app",
		Credentials: Credentials{User: "admin", Password: "pw"},
	}
}

func TestClientCommands(t *testing.T) {
	for _, test := range []struct {
		args   []string
		tls    *MySQLTLS
		want   string
		secret string
	}{
		{[]string{"postgres", "status"}, nil,
			"psql -h 127.0.0.1 -p 5432 -d app -U admin -X -v ON_ERROR_STOP=1 -c '" + postgresStatusQuery + "'", "PGPASSWORD=pw"},
		{[]string{"postgres", "import", "dump.sql", "--", "-q"}, nil,
			"psql -h 127.0.0.1 -p 5432 -d app -U admin -v ON_ERROR_STOP=1 -f dump.sql -q", "PGPASSWORD=pw"},
		{[]string{"postgres", "restore", "dump.pgdump"}, nil,
			"pg_restore -h 127.0.0.1 -p 5432 -d app -U admin -- dump.pgdump", "PGPASSWORD=pw"},
		{[]string{"mysql", "connect"}, &MySQLTLS{CA: "ca.pem"},
			"mysql --ssl-ca=ca.pem --protocol=TCP -h 127.0.0.1 -P 5432 -D app -u admin", "MYSQL_PWD=pw"},
		{[]string{"mysql", "connect", "admin", "-e", "SELECT 1"}, &MySQLTLS{Mode: "PREFERRED"},
			"mysql --ssl-mode=PREFERRED --protocol=TCP -h 127.0.0.1 -P 5432 -D app -u admin -e 'SELECT 1'", "MYSQL_PWD=pw"},
		{[]string{"mysql", "dump", "out.sql", "--", "--no-data"}, nil,
			"mysqldump --single-transaction --quick --lock-tables=false --protocol=TCP -h 127.0.0.1 -P 5432 -u admin --no-data -- app", "MYSQL_PWD=pw"},
	} {
		request, err := Parse(test.args)

		if err != nil {
			t.Fatalf("%q: %v", test.args, err)
		}

		db := connection()
		db.MySQLTLS = test.tls
		command := request.client(db)

		if got := process.QuoteArgs(command.Arguments); got != test.want {
			t.Errorf("%q:\n got  %s\n want %s", test.args, got, test.want)
		}

		if !slices.Equal(command.Secrets, []string{test.secret}) {
			t.Errorf("%q: secrets = %q", test.args, command.Secrets)
		}

		if strings.Contains(command.String(), "pw") {
			t.Errorf("%q: password visible in %s", test.args, command.String())
		}
	}
}

func TestPostgresImportInOneTransaction(t *testing.T) {
	request, _ := Parse([]string{"postgres", "import", "dump.sql"})
	request.SingleTransaction = true

	if got, want := process.QuoteArgs(request.client(connection()).Arguments),
		"psql -h 127.0.0.1 -p 5432 -d app -U admin -v ON_ERROR_STOP=1 -f dump.sql --single-transaction"; got != want {
		t.Fatalf("got %s", got)
	}
}

// Only connect asks for a missing password, and not for a plan of a
// configured one, so that the plan shows what runs.
func TestMySQLPromptsForMissingPassword(t *testing.T) {
	for _, test := range []struct {
		args       []string
		configured bool
		prompt     bool
	}{
		{[]string{"mysql", "connect"}, false, true},
		{[]string{"mysql", "connect"}, true, false},
		{[]string{"mysql", "dump", "out.sql"}, false, true},
		{[]string{"mysql", "dump", "out.sql"}, true, false},
		{[]string{"mysql", "import", "in.sql"}, false, true},
	} {
		request, _ := Parse(test.args)
		db := connection()
		db.Password, db.PasswordConfigured = "", test.configured
		command := request.client(db)

		if slices.Contains(command.Arguments, "-p") != test.prompt || len(command.Secrets) != 0 {
			t.Errorf(
				"%q, configured %v: arguments %q, secrets %q",
				test.args,
				test.configured,
				command.Arguments,
				command.Secrets,
			)
		}
	}

	// The statements of a configured password do not ask either.
	admin := connection()
	admin.Password, admin.PasswordConfigured = "", true

	lifecycle, err := Lifecycle{Dialect: "mysql", Operation: "create"}.Command(admin)

	if err != nil || slices.Contains(lifecycle.Arguments, "-p") ||
		slices.Contains(mysqlScript(admin, "SELECT 1;", true).Arguments, "-p") {
		t.Errorf("statements ask for a password: %v, %q", err, lifecycle.Arguments)
	}
}

func TestParseRejectsInvalidRequests(t *testing.T) {
	for _, args := range [][]string{
		{"oracle", "connect"},
		{"mysql", "restore", "x"},
		{"postgres", "dump"},
		{"postgres", "status", "user", "extra"},
		{"postgres", "import", "dump.sql", "user", "extra"},
		{"postgres", "nope"},
	} {
		if _, err := Parse(args); err == nil {
			t.Errorf("Parse(%q) succeeded", args)
		}
	}
}

func TestPostgresDumpReplacesFileOnlyOnSuccess(t *testing.T) {
	directory := t.TempDir()
	target := filepath.Join(directory, "backup.sql")

	if err := os.WriteFile(target, []byte("previous"), 0o600); err != nil {
		t.Fatal(err)
	}

	runner := &processtest.Runner{}
	runner.On("pg_dump").Fails(1, "connection refused")
	request := Request{Dialect: "postgres", Operation: "dump", File: target, Runner: runner}

	if err := request.Run(context.Background(), connection()); err == nil {
		t.Fatal("failed dump succeeded")
	}

	if data, _ := os.ReadFile(target); string(data) != "previous" {
		t.Fatalf("existing dump was replaced: %q", data)
	}

	if !strings.Contains(
		runner.Text(),
		"pg_dump -h 127.0.0.1 -p 5432 -d app -U admin -f "+directory+"/.taito-dump-",
	) {
		t.Fatalf("command = %s", runner.Text())
	}
}

func TestMigrationPassesPasswordAsSecret(t *testing.T) {
	directory := t.TempDir()

	if err := os.WriteFile(filepath.Join(directory, "sqitch.conf"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	runner := &processtest.Runner{}
	migration := Migration{
		Directory:  directory,
		Dialect:    "postgres",
		Connection: connection(),
		Runner:     runner,
	}

	if err := migration.Run(context.Background(), "deploy", []string{"--verify"}); err != nil {
		t.Fatal(err)
	}

	if got := runner.Text(); got != "sqitch -h 127.0.0.1 -p 5432 -d app -u admin deploy --verify" {
		t.Fatalf("command = %s", got)
	}

	if !slices.Equal(runner.Calls[0].Secrets, []string{"SQITCH_PASSWORD=pw"}) {
		t.Fatalf("secrets = %q", runner.Calls[0].Secrets)
	}
}

func TestEmptyPasswordLeavesVariableUnset(t *testing.T) {
	if got := passwordSecret("PGPASSWORD", ""); got != nil {
		t.Fatalf("passwordSecret = %q", got)
	}

	if got := passwordSecret("PGPASSWORD", "pw"); !slices.Equal(got, []string{"PGPASSWORD=pw"}) {
		t.Fatalf("passwordSecret = %q", got)
	}
}
