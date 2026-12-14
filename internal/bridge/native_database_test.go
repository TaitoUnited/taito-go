package bridge

import (
	"bytes"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/database"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

const (
	managerPassword = "manager-password-0123456789"
	appPassword     = "app-password-0123456789"
	confirmScript   = `taito::confirm "$@"`
)

// databaseStep is a step of the remote PostgreSQL database app, whose proxy
// has no TLS, with the manager and app passwords in the secrets.
func databaseStep(
	t *testing.T,
	env map[string]string,
	args ...string,
) (nativeStep, *bytes.Buffer, *processtest.Runner) {
	t.Helper()

	values := map[string]string{
		"taito_env":        "dev",
		"taito_target_env": "dev",
		"taito_version":    "1",
		"taito_plugin_path": filepath.Join(
			"..",
			"..",
			"legacy",
			"plugins",
			"postgres-db",
		),
		"database_name":                   "app",
		"database_host":                   "127.0.0.1",
		"database_port":                   "5001",
		"database_instance":               "common",
		"taito_command_requires_db_proxy": "true",
		"database_proxy_ssl_enabled":      "false",
		"taito_secret_names":              "app-db-mgr.password app-db-app.password",
		"secret_value_0":                  managerPassword,
		"secret_value_1":                  appPassword,
	}
	maps.Copy(values, env)

	return testStep(t, values, args...)
}

// assertCommands checks the commands that the step ran, without the
// prompts, and that no password was among their arguments.
func assertCommands(t *testing.T, runner *processtest.Runner, want ...string) {
	t.Helper()

	var lines []string

	for _, command := range runner.Calls {
		if command.Arguments[0] != "/bin/bash" {
			lines = append(lines, process.QuoteArgs(command.Arguments))
		}
	}

	if !slices.Equal(lines, want) {
		t.Fatalf("ran\n%s\nwant\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}

	if text := runner.Text(); strings.Contains(text, managerPassword) ||
		strings.Contains(text, appPassword) {
		t.Fatalf("a password is in the arguments: %s", text)
	}
}

// prompts are the confirmations that the step asked.
func prompts(runner *processtest.Runner) []string {
	var asked []string

	for _, command := range runner.Calls {
		if slices.Contains(command.Arguments, confirmScript) {
			asked = append(asked, command.Arguments[4])
		}
	}

	return asked
}

func TestDatabaseCredentialsPreferenceOrder(t *testing.T) {
	postgres := database.Request{Dialect: "postgres", Operation: "connect"}
	mysqlDump := database.Request{Dialect: "mysql", Operation: "dump"}

	for _, test := range []struct {
		name    string
		request database.Request
		values  map[string]string
		want    database.Credentials
	}{
		{"explicit username wins", database.Request{Dialect: "postgres", Username: "me"},
			map[string]string{"database_default_username": "d", "database_default_password": "p"}, database.Credentials{User: "me"}},
		{"default pair", postgres,
			map[string]string{"database_default_username": "d", "database_default_password": "dp", "database_build_username": "b", "database_build_password": "bp"},
			database.Credentials{User: "d", Password: "dp"}},
		{"build pair", postgres,
			map[string]string{"database_build_username": "b", "database_build_password": "bp"}, database.Credentials{User: "b", Password: "bp"}},
		{"app pair with the default password", postgres,
			map[string]string{"database_app_username": "a", "database_app_password": "ap", "taito_default_password": "x"},
			database.Credentials{User: "a", Password: "ap"}},
		{"build user without password", postgres,
			map[string]string{"database_build_username": "b", "taito_default_password": "x"}, database.Credentials{User: "b"}},
		{"fallback user", postgres, map[string]string{}, database.Credentials{User: "app_fallback"}},
		{"local MySQL dump uses the fallback", mysqlDump,
			map[string]string{"taito_env": "local", "database_build_username": "b", "database_build_password": "bp"},
			database.Credentials{User: "app_fallback"}},
	} {
		got := databaseCredentials(env(test.values), test.request, "app_fallback")

		if got != test.want {
			t.Errorf("%s: %+v, want %+v", test.name, got, test.want)
		}
	}
}

func TestForDatabaseExportsTheSettingsOfTheTarget(t *testing.T) {
	step, _, _ := testStep(t, map[string]string{
		"database_name":                   "main",
		"db_report_name":                  "report",
		"db_report_type":                  "mysql",
		"db_database_port":                "5000",
		"db_report_app_username":          "report_app@server",
		"db_report_username":              "admin",
		"db_report_real_host":             "10.0.0.1",
		"db_report_host":                  "127.0.0.1",
		"taito_command_requires_database": "true",
		"taito_command_requires_db_proxy": "false",
	})
	db := step.forDatabase("report")

	for name, want := range map[string]string{
		"taito_target": "report", "database_name": "report", "database_type": "mysql", "database_port": "5000",
		"database_host": "10.0.0.1", "database_app_username_internal": "report_app",
		"database_username_internal": "admin", "database_create": "",
	} {
		if got := db.getenv(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}

	// A target without settings keeps the exported database.
	if got := step.forDatabase("other").getenv("database_name"); got != "main" {
		t.Errorf("unconfigured target: database_name = %q", got)
	}
}

func TestExposeDatabaseUsersReadsTheSecrets(t *testing.T) {
	step, output, _ := databaseStep(t, map[string]string{
		"secret_changed_1":         "true",
		"database_viewer_username": "viewer",
		"database_viewer_secret":   "viewer.password",
	})
	users := step.exposeDatabaseUsers()

	for name, want := range map[string]string{
		"database_build_username": "app", "database_build_password": managerPassword, "database_build_password_changed": "",
		"database_app_username": "app_app", "database_app_password": appPassword, "database_app_password_changed": "true",
		"database_viewer_username": "viewer", "database_viewer_password": "",
	} {
		if got := users.getenv(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}

	if output.Len() != 0 {
		t.Errorf("printed %q", output)
	}

	legacy, _, _ := databaseStep(
		t,
		map[string]string{"taito_version": "", "taito_secret_names": "db.app.build"},
	)

	if got := legacy.exposeDatabaseUsers().
		getenv("database_build_password"); got != managerPassword {
		t.Errorf("legacy secret name: %q", got)
	}

	none, output, _ := databaseStep(t, map[string]string{"taito_secret_names": ""})
	none.exposeDatabaseUsers()

	if !strings.Contains(output.String(), "run 'taito-go auth:dev'") {
		t.Errorf("missing warning in %q", output)
	}
}

func TestDatabaseManagerUser(t *testing.T) {
	for _, test := range []struct {
		env          map[string]string
		user, secret string
	}{
		{map[string]string{"database_name": "app", "taito_version": "1"}, "app", "app-db-mgr.password"},
		{map[string]string{"database_name": "app"}, "app", "db.app.build"},
		{map[string]string{"database_name": "app", "taito_version": "1", "database_mgr_username": "owner", "database_mgr_secret": "owner.password"}, "owner", "owner.password"},
	} {
		if user, secret := databaseManagerUser(
			func(name string) string { return test.env[name] },
		); user != test.user ||
			secret != test.secret {
			t.Errorf("%v: %s, %s", test.env, user, secret)
		}
	}
}

func TestDatabaseClientsKeepThePasswordInTheEnvironment(t *testing.T) {
	step, _, runner := databaseStep(t, nil)

	if err := postgresDialect.client("status")(step); err != nil {
		t.Fatal(err)
	}

	command := runner.Calls[0]

	if line := process.QuoteArgs(
		command.Arguments[:9],
	); line != "psql -h 127.0.0.1 -p 5001 -d app -U app" {
		t.Errorf("ran %s", line)
	}

	if !slices.Equal(command.Secrets, []string{"PGPASSWORD=" + managerPassword}) ||
		!slices.Equal(command.Environment, []string{"PGSSLMODE=prefer"}) {
		t.Errorf("secrets %q, environment %q", command.Secrets, command.Environment)
	}

	assertCommands(t, runner, process.QuoteArgs(command.Arguments))

	// An explicit user gives the password itself, and the client gets the
	// rest of the arguments after the connection options.
	step, _, runner = databaseStep(t, nil, "someone", "-c", "SELECT 1")

	if err := postgresDialect.client("connect")(step); err != nil {
		t.Fatal(err)
	}

	if command := runner.Calls[0]; !slices.Equal(
		command.Arguments[len(command.Arguments)-4:],
		[]string{"-U", "someone", "-c", "SELECT 1"},
	) ||
		command.Secrets != nil {
		t.Errorf("ran %s with %d secrets", command, len(command.Secrets))
	}

	// status takes only a username.
	step, output, runner := databaseStep(t, nil, "someone", "extra")

	if err := postgresDialect.client(
		"status",
	)(
		step,
	); !errors.Is(err, ExitStatus(2)) ||
		len(runner.Calls) != 0 ||
		output.String() != "ERROR: Unexpected arguments: extra\nUsage: taito db status[:TARGET][:ENV] [USERNAME]\n" {
		t.Errorf("%v, ran %q, printed %q", err, runner.Lines(), output)
	}

	step, _, runner = databaseStep(
		t,
		map[string]string{"database_type": "mysql", "database_proxy_ssl_enabled": ""},
	)

	if err := mysqlDialect.client("connect")(step); err != nil {
		t.Fatal(err)
	}

	assertCommands(t, runner, "mysql --ssl-ca= -h 127.0.0.1 -P 5001 -D app -u app")

	if !slices.Equal(runner.Calls[0].Secrets, []string{"MYSQL_PWD=" + managerPassword}) {
		t.Errorf("secrets %q", runner.Calls[0].Secrets)
	}
}

func TestMySQLPrefersTLSLocally(t *testing.T) {
	for _, test := range []struct {
		env  map[string]string
		want string
	}{
		{map[string]string{"taito_env": "local", "database_proxy_ssl_enabled": ""}, "mysql --ssl-mode=PREFERRED -h"},
		{map[string]string{"taito_env": "local", "database_proxy_ssl_enabled": "true"}, "mysql --ssl-ca= -h"},
		{map[string]string{"taito_env": "local"}, "mysql -h"},
		{map[string]string{"database_proxy_ssl_enabled": ""}, "mysql --ssl-ca= -h"},
	} {
		test.env["database_type"] = "mysql"
		step, _, runner := databaseStep(t, test.env)

		if err := mysqlDialect.client("connect")(step); err != nil {
			t.Fatal(err)
		}

		if got := runner.Text(); !strings.HasPrefix(got, test.want) {
			t.Errorf("%q: ran %s", test.env, got)
		}
	}
}

func TestPostgresClientsRequireTLSWithTheInstanceCertificates(t *testing.T) {
	t.Chdir(t.TempDir())
	step, _, runner := databaseStep(t, map[string]string{
		"database_proxy_ssl_enabled": "",
		"taito_secret_names":         "common-db-ssl.ca common-db-ssl.cert common-db-ssl.key app-db-mgr.password",
		"secret_value_0":             "secret_file:/ca",
		"secret_value_1":             "secret_file:/cert",
		"secret_value_2":             "secret_file:/key",
		"secret_value_3":             managerPassword,
	}, "dump.sql", "--", "--schema=x")
	runner.On("pg_dump").Respond = func(command process.Command) string {
		_ = os.WriteFile(command.Arguments[len(command.Arguments)-1], []byte("dump"), 0o600)
		return ""
	}

	if err := postgresDialect.client("dump")(step); err != nil {
		t.Fatal(err)
	}

	command := runner.Calls[0]
	want := []string{"PGSSLMODE=require", "PGSSLROOTCERT=/ca", "PGSSLCERT=/cert", "PGSSLKEY=/key"}

	if !slices.Equal(command.Environment, want) ||
		!slices.Contains(command.Arguments, "--schema=x") {
		t.Errorf("ran %s with %q", command, command.Environment)
	}

	if data, err := os.ReadFile("dump.sql"); err != nil || string(data) != "dump" {
		t.Errorf("dump %q, %v", data, err)
	}
}

func TestPostgresChangesNeedConfirmation(t *testing.T) {
	drop := postgresChange("Delete", "drop")
	dropCommand := "psql -h 127.0.0.1 -p 5001 -d postgres -U app -X -v ON_ERROR_STOP=1 -v database=app -v databaseold=app_old -f " +
		filepath.Join(
			"..",
			"..",
			"legacy",
			"plugins",
			"postgres-db",
			"resources",
			"drop.sql",
		)

	// Without a terminal, only --yes confirms.
	step, output, runner := databaseStep(t, map[string]string{"taito_mode": "ci"})

	if err := drop(
		step,
	); !errors.Is(err, ExitStatus(2)) || len(runner.Calls) != 0 ||
		!strings.Contains(output.String(), "Pass --yes") {
		t.Fatalf("%v, ran %q, printed %q", err, runner.Lines(), output)
	}

	step, _, runner = databaseStep(t, map[string]string{"taito_mode": "ci"}, "--yes")

	if err := drop(step); err != nil {
		t.Fatal(err)
	}

	assertCommands(t, runner, dropCommand)

	// On a terminal it asks, and declining skips the step.
	interactive(t)
	step, _, runner = databaseStep(t, nil)
	runner.On("/bin/bash", "-c", confirmScript).Fails(130, "")

	if err := drop(step); err != nil {
		t.Fatal(err)
	}

	assertCommands(t, runner)

	if asked := prompts(runner); !slices.Equal(asked, []string{"Delete postgres database app"}) {
		t.Errorf("asked %q", asked)
	}

	step, _, runner = databaseStep(t, nil)
	runner.On("/bin/bash", "-c", confirmScript).Fails(1, "")

	if err := drop(step); !errors.Is(err, ExitStatus(1)) {
		t.Errorf("failed confirmation: %v", err)
	}
}

// interactive makes the steps of the test see a terminal.
func interactive(t *testing.T) {
	t.Helper()

	previous := terminalInput
	terminalInput = func(any) bool { return true }

	t.Cleanup(func() { terminalInput = previous })
}

// twoDatabases configures the PostgreSQL database app and the MySQL
// database shop, whose secrets are in the step.
var twoDatabases = map[string]string{
	"taito_databases":               "app shop",
	"db_app_name":                   "app",
	"db_app_type":                   "pg",
	"db_app_host":                   "127.0.0.1",
	"db_app_port":                   "5001",
	"db_app_master_username":        "admin",
	"db_app_master_password_hint":   "See the vault",
	"db_shop_name":                  "shop",
	"db_shop_type":                  "mysql",
	"db_shop_host":                  "127.0.0.1",
	"db_shop_port":                  "6001",
	"taito_secret_names":            "app-db-mgr.password app-db-app.password shop-db-mgr.password shop-db-app.password shop-db-viewer.password",
	"secret_value_2":                managerPassword,
	"secret_value_3":                appPassword,
	"secret_value_4":                "viewer-password-0123456789",
	"db_shop_viewer_username":       "shopv",
	"db_shop_viewer_secret":         "shop-db-viewer.password",
	"db_database_proxy_ssl_enabled": "false",
}

func TestEnvironmentHooksManageTheDatabasesOfTheirDialect(t *testing.T) {
	interactive(t)

	resources := filepath.Join("..", "..", "legacy", "plugins", "postgres-db", "resources")
	pgAdmin := "psql -h 127.0.0.1 -p 5001 -d postgres -U admin -X -v ON_ERROR_STOP=1 -v database=app -v dbusermaster=admin -v dbusermgr=app -v dbuserapp=app_app -v dbuserviewer= "

	for _, test := range []struct {
		name    string
		dialect databaseDialect
		run     func(databaseDialect, nativeStep) error
		want    []string
		output  string
	}{
		{"postgres create", postgresDialect, (databaseDialect).createDatabases, []string{
			pgAdmin + "-f - -f " + filepath.Join(resources, "create-users.sql"),
			"psql -h 127.0.0.1 -p 5001 -d postgres -U app -X -v ON_ERROR_STOP=1 -A -t -c 'SELECT 1 FROM pg_database WHERE datname = '\\''app'\\'''",
			"psql -h 127.0.0.1 -p 5001 -d postgres -U app -X -v ON_ERROR_STOP=1 -v database=app -v dbusermaster=admin -v dbusermgr=app -v dbuserapp=app_app -v dbuserviewer= -v 'collate='\\''fi_FI.UTF-8'\\''' -v collation=fi_FI.UTF-8 -v template=template0 -f " + filepath.Join(resources, "create.sql"),
			"psql -h 127.0.0.1 -p 5001 -d app -U app -X -v ON_ERROR_STOP=1 -v database=app -v dbusermaster=admin -v dbusermgr=app -v dbuserapp=app_app -v dbuserviewer= -f " + filepath.Join(resources, "grant-users.sql"),
		}, "Creating database(s)\nHINT: You can get the admin user password from:\nSee the vault\nCreated database app\n"},
		{"postgres delete", postgresDialect, (databaseDialect).deleteDatabases, []string{
			"psql -h 127.0.0.1 -p 5001 -d postgres -U app -X -v ON_ERROR_STOP=1 -v database=app -v databaseold=app_old -f " + filepath.Join(resources, "drop.sql"),
			pgAdmin + "-f " + filepath.Join(resources, "drop-users.sql"),
		}, "previously.\nHINT: You can get the admin user password from:\nSee the vault\n"},
		{"mysql create", mysqlDialect, (databaseDialect).createDatabases, []string{
			"mysql -h 127.0.0.1 -P 6001 -D mysql -u root --protocol=TCP --batch --skip-force --binary-mode",
			"mysql -h 127.0.0.1 -P 6001 -D mysql -u root --protocol=TCP --batch --skip-force --binary-mode",
		}, "Password for user root:\nCreated database shop\n"},
		{"mysql delete", mysqlDialect, (databaseDialect).deleteDatabases, []string{
			"mysql -h 127.0.0.1 -P 6001 -D mysql -u root --protocol=TCP --batch --skip-force --binary-mode",
			"mysql -h 127.0.0.1 -P 6001 -D mysql -u root --protocol=TCP --batch --skip-force --binary-mode",
		}, "HINT: You can get the root user password from:\n\nPassword for user root:\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			step, output, runner := databaseStep(t, maps.Clone(twoDatabases))
			step.streams.Stdin = strings.NewReader("root-password\n")

			if err := test.run(test.dialect, step); err != nil {
				t.Fatal(err)
			}

			assertCommands(t, runner, test.want...)

			for _, command := range runner.Calls {
				if command.Arguments[0] == "mysql" &&
					!slices.Equal(command.Secrets, []string{"MYSQL_PWD=root-password"}) {
					t.Errorf("secrets %q", command.Secrets)
				}
			}

			if !strings.Contains(output.String(), test.output) {
				t.Errorf("printed %q", output)
			}

			if asked := prompts(
				runner,
			); len(asked) != 1 ||
				!strings.Contains(asked[0], test.dialect.name+" database ") {
				t.Errorf("asked %q", asked)
			}
		})
	}
}

func TestEnvironmentHooksSkipLocalAndUnmanagedDatabases(t *testing.T) {
	step, output, runner := databaseStep(t, map[string]string{"taito_env": "local"})

	for _, hook := range []func(databaseDialect, nativeStep) error{
		(databaseDialect).createDatabases, (databaseDialect).deleteDatabases, (databaseDialect).rotatePasswords,
		(databaseDialect).recreateDatabases,
	} {
		if err := hook(postgresDialect, step); err != nil {
			t.Fatal(err)
		}
	}

	if len(runner.Calls) != 0 ||
		output.String() != "Skipping database create for local environment\nSkipping database recreate for local environment\n" {
		t.Errorf("ran %q, printed %q", runner.Lines(), output)
	}

	values := maps.Clone(twoDatabases)
	values["db_app_create"] = "false"
	step, _, runner = databaseStep(t, values)
	runner.On("/bin/bash", "-c", confirmScript).Fails(130, "")

	if err := postgresDialect.createDatabases(step); err != nil || len(runner.Calls) != 0 {
		t.Errorf("%v, ran %q", err, runner.Lines())
	}

	// Declining one database continues with the next.
	interactive(t)
	step, _, runner = databaseStep(t, maps.Clone(twoDatabases))
	runner.On("/bin/bash", "-c", confirmScript).Fails(130, "")

	if err := mysqlDialect.createDatabases(
		step,
	); err != nil || len(prompts(runner)) != 1 ||
		len(runner.Calls) != 1 {
		t.Errorf("%v, ran %q", err, runner.Lines())
	}
}

func TestEnvironmentHooksConfirmLikeTheDatabaseCommands(t *testing.T) {
	values := maps.Clone(twoDatabases)
	values["taito_mode"] = "ci"
	values["MYSQL_PWD"] = "root-password"
	// Creating defaults to yes, also in CI/CD.
	step, _, runner := databaseStep(t, values)

	if err := mysqlDialect.createDatabases(
		step,
	); err != nil || len(runner.Calls) != 2 ||
		len(prompts(runner)) != 0 {
		t.Errorf("create: %v, ran %q", err, runner.Lines())
	}

	// Deleting requires --yes in CI/CD.
	step, output, runner := databaseStep(t, values)

	if err := mysqlDialect.deleteDatabases(
		step,
	); !errors.Is(err, ExitStatus(2)) ||
		len(runner.Calls) != 0 ||
		!strings.Contains(output.String(), "Pass --yes") {
		t.Errorf("delete: %v, ran %q", err, runner.Lines())
	}

	step, _, runner = databaseStep(t, values, "--yes")

	if err := mysqlDialect.deleteDatabases(
		step,
	); err != nil || len(runner.Calls) != 2 ||
		len(prompts(runner)) != 0 {
		t.Errorf("delete --yes: %v, ran %q", err, runner.Lines())
	}

	// On a terminal deleting asks with the default no, creating with yes.
	interactive(t)
	delete(values, "taito_mode")

	for _, test := range []struct {
		run   func(databaseDialect, nativeStep) error
		reply string
	}{{(databaseDialect).deleteDatabases, "no"}, {(databaseDialect).createDatabases, "yes"}} {
		step, _, runner = databaseStep(t, values)
		runner.On("/bin/bash", "-c", confirmScript).Fails(130, "")

		err := test.run(mysqlDialect, step)
		// taito::confirm defaults to yes without a reply.
		reply := "yes"

		if len(runner.Calls) == 1 && len(runner.Calls[0].Arguments) > 5 {
			reply = runner.Calls[0].Arguments[5]
		}

		if err != nil || len(runner.Calls) != 1 || reply != test.reply {
			t.Errorf("%v, ran %q", err, runner.Lines())
		}
	}
}

func TestMySQLAdministratorPasswordIsAskedOnce(t *testing.T) {
	values := maps.Clone(twoDatabases)
	values["db_app_type"] = "mysql"
	values["db_app_viewer_username"], values["db_app_viewer_secret"] = "appv", "shop-db-viewer.password"
	// Both databases are on the same server.
	values["db_app_port"] = "6001"
	delete(values, "db_app_master_username")
	step, output, runner := databaseStep(t, values, "--yes")
	step.state = newChainState()
	step.streams.Stdin = strings.NewReader("root-password\n")

	if err := mysqlDialect.recreateDatabases(step); err != nil {
		t.Fatal(err)
	}

	if strings.Count(output.String(), "Password for user root:") != 1 || len(runner.Calls) != 8 {
		t.Errorf("printed %q, ran %q", output, runner.Lines())
	}

	for _, command := range runner.Calls {
		if !slices.Equal(command.Secrets, []string{"MYSQL_PWD=root-password"}) {
			t.Errorf("%s: secrets %q", command, command.Secrets)
		}
	}
}

func TestSecretRotateSetsChangedPasswords(t *testing.T) {
	values := maps.Clone(twoDatabases)
	step, output, runner := databaseStep(t, values)

	if err := mysqlDialect.rotatePasswords(
		step,
	); err != nil || len(runner.Calls) != 0 ||
		output.Len() != 0 {
		t.Fatalf("unchanged passwords: %v, ran %q, printed %q", err, runner.Lines(), output)
	}

	values["secret_changed_3"] = "true"
	values["root_password"] = "root-password"
	step, output, runner = databaseStep(t, values)

	if err := mysqlDialect.rotatePasswords(step); err != nil {
		t.Fatal(err)
	}

	assertCommands(
		t,
		runner,
		"mysql -h 127.0.0.1 -P 6001 -D mysql -u root --protocol=TCP --batch --skip-force --binary-mode",
	)
	command := runner.Calls[len(runner.Calls)-1]

	if !slices.Equal(command.Secrets, []string{"MYSQL_PWD=root-password"}) ||
		!strings.Contains(runner.Inputs[len(runner.Calls)-1], appPassword) {
		t.Errorf("secrets %q, input %v", command.Secrets, runner.Inputs)
	}

	if !strings.HasSuffix(output.String(), "Altered database user passwords for database shop\n") {
		t.Errorf("printed %q", output)
	}

	if asked := prompts(
		runner,
	); !slices.Equal(
		asked,
		[]string{"Set new passwords for mysql database shop"},
	) {
		t.Errorf("asked %q", asked)
	}
}

func TestMySQLRecreateConfirmsEachDatabase(t *testing.T) {
	values := maps.Clone(twoDatabases)
	values["db_app_type"] = "mysql"
	values["db_app_viewer_username"], values["db_app_viewer_secret"] = "appv", "shop-db-viewer.password"
	values["MYSQL_PWD"] = "root-password"
	step, output, runner := databaseStep(t, values, "--yes")

	if err := mysqlDialect.recreateDatabases(step); err != nil {
		t.Fatal(err)
	}

	if calls := len(runner.Calls); calls != 8 || len(prompts(runner)) != 0 {
		t.Errorf("ran %q", runner.Lines())
	}

	if strings.Count(output.String(), "Created database") != 2 {
		t.Errorf("printed %q", output)
	}

	step, _, runner = databaseStep(t, values)

	if err := mysqlDialect.recreateDatabases(
		step,
	); !errors.Is(err, ExitStatus(2)) ||
		len(runner.Calls) != 0 {
		t.Errorf("noninteractive: %v, ran %q", err, runner.Lines())
	}
}

func TestKillPostgresSessionsUsesTheFirstUser(t *testing.T) {
	step, _, runner := databaseStep(t, nil, "--yes", "someone")

	if err := step.killPostgresSessions(); err != nil {
		t.Fatal(err)
	}

	assertCommands(
		t,
		runner,
		"psql -h 127.0.0.1 -p 5001 -d postgres -U someone -X -v ON_ERROR_STOP=1 -c "+
			process.Quote(
				"SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE pid <> pg_backend_pid() AND datname = E'app'",
			),
	)
}

func TestDatabaseStepsApplyToTheirDialect(t *testing.T) {
	for _, test := range []struct {
		command, env, kind string
		plugins            []string
	}{
		{"db-connect", "dev", "pg", []string{"postgres-db"}},
		{"db-connect", "dev", "mysql", []string{"mysql-db"}},
		{"db-connect", "dev", "", []string{"mysql-db", "postgres-db"}},
		{"db-recreate", "dev", "pg", []string{"mysql-db", "postgres-db"}},
		{"db-recreate", "local", "pg", []string{"mysql-db"}},
		{"db-status", "dev", "mysql", nil},
	} {
		step, _, _ := testStep(
			t,
			map[string]string{"taito_env": test.env, "database_type": test.kind},
		)

		var plugins []string

		builtinSteps.Each(func(command string, added goStep) {
			if command == test.command && added.Applies(step) &&
				(added.Plugin == "postgres-db" || added.Plugin == "mysql-db") {
				plugins = append(plugins, added.Plugin)
			}
		})
		slices.Sort(plugins)

		if !slices.Equal(plugins, test.plugins) {
			t.Errorf("%s:%s with %q: %q", test.command, test.env, test.kind, plugins)
		}
	}
}
