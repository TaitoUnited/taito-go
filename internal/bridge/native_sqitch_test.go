package bridge

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// sqitchProject creates the Sqitch configuration of the databases in the
// working directory.
func sqitchProject(t *testing.T, databases ...string) {
	t.Helper()
	t.Chdir(t.TempDir())

	for _, name := range databases {
		if err := os.MkdirAll(name, 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(filepath.Join(name, "sqitch.conf"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func sqitchStep(handler string) nativeHandler {
	for _, added := range sqitchSteps() {
		if added.command == handler {
			return added.step.Run
		}
	}

	panic("no sqitch step " + handler)
}

func TestSqitchDeploysEveryDatabaseAsTheManager(t *testing.T) {
	sqitchProject(t, "app", "shop")

	values := maps.Clone(twoDatabases)
	values["db_shop_proxy_ssl_enabled"] = "true"
	values["taito_secret_names"] += " common-db-ssl.ca"
	values["secret_value_5"] = "secret_file:/ca"
	values["db_database_instance"] = "common"
	step, output, runner := databaseStep(t, values, "--to", "@HEAD^")

	if err := sqitchStep("db-deploy")(step); err != nil {
		t.Fatal(err)
	}

	assertCommands(
		t,
		runner,
		"sqitch -h 127.0.0.1 -p 5001 -d app -u app deploy --to '@HEAD^' --set 'env='\\''dev'\\'''",
		"sqitch -h 127.0.0.1 -p 6001 -d shop -u shop --registry shop --set ssl-ca=/ca deploy --to '@HEAD^' --set 'env='\\''dev'\\'''",
	)

	for index, want := range []string{managerPassword, managerPassword} {
		command := runner.Calls[index]

		if !slices.Equal(command.Secrets, []string{"SQITCH_PASSWORD=" + want}) ||
			command.Directory != []string{"app", "shop"}[index] {
			t.Errorf(
				"ran %s in %q with %d secrets",
				command,
				command.Directory,
				len(command.Secrets),
			)
		}
	}

	if !slices.Equal(runner.Calls[0].Environment, []string{"PGSSLMODE=prefer"}) ||
		runner.Calls[1].Environment != nil {
		t.Errorf("environments %q, %q", runner.Calls[0].Environment, runner.Calls[1].Environment)
	}

	if output.String() != "Deploying changes to database app\nDeploying changes to database shop\n" {
		t.Errorf("printed %q", output)
	}
}

func TestSqitchOperationsPassTheirArguments(t *testing.T) {
	sqitchProject(t, "database")

	local := map[string]string{
		"taito_env":              "local",
		"taito_target_env":       "local",
		"taito_default_password": "secret",
		"database_type":          "mysql",
	}

	for _, test := range []struct {
		handler string
		env     map[string]string
		args    []string
		want    string
	}{
		{"db-add", local, []string{"table", "-n", "A table"}, "sqitch add table -n 'A table'"},
		{"db-log", local, []string{"ignored"}, "sqitch -h 127.0.0.1 -p 5001 -d app -u root --registry app log"},
		{"db-rebase", nil, []string{"--onto", "@HEAD^", "-y"},
			"sqitch -h 127.0.0.1 -p 5001 -d app -u app rebase --onto '@HEAD^' -y --set 'env='\\''dev'\\'''"},
		{"db-rebase", nil, nil, "sqitch -h 127.0.0.1 -p 5001 -d app -u app rebase --set 'env='\\''dev'\\'''"},
		{"db-revert", nil, []string{"--to", "@HEAD^"},
			"sqitch -h 127.0.0.1 -p 5001 -d app -u app revert --to '@HEAD^' --set 'env='\\''dev'\\'''"},
	} {
		step, _, runner := databaseStep(t, test.env, test.args...)

		if err := sqitchStep(test.handler)(step); err != nil {
			t.Fatal(err)
		}

		if got := runner.Text(); got != test.want {
			t.Errorf("%s %q: ran %s", test.handler, test.args, got)
		}

		if test.env != nil &&
			!slices.Equal(runner.Calls[0].Secrets, []string{"SQITCH_PASSWORD=secret"}) {
			t.Errorf("%s: secrets %q", test.handler, runner.Calls[0].Secrets)
		}
	}
}

func TestSqitchAsksTheManagerPasswordWithoutASecret(t *testing.T) {
	sqitchProject(t, "database")
	step, output, runner := databaseStep(
		t,
		map[string]string{"taito_secret_names": "", "taito_quiet": "true"},
	)
	step.streams.Stdin = strings.NewReader("typed\n")

	if err := step.sqitch("log"); err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(output.String(), "Password for app:\n") ||
		!slices.Equal(runner.Calls[0].Secrets, []string{"SQITCH_PASSWORD=typed"}) {
		t.Errorf("printed %q, secrets %q", output, runner.Calls[0].Secrets)
	}
}

func TestSqitchSkipsDatabasesWithoutConfiguration(t *testing.T) {
	sqitchProject(t)
	step, output, runner := databaseStep(t, nil)

	if err := sqitchStep("db-log")(step); err != nil || len(runner.Calls) != 0 ||
		output.String() != "SKIP: File './database/sqitch.conf' does not exist.\n" {
		t.Errorf("%v, ran %q, printed %q", err, runner.Lines(), output)
	}
}

func TestSqitchInitFailsWithTheDeploy(t *testing.T) {
	sqitchProject(t, "app")

	values := map[string]string{"taito_databases": "app", "db_app_name": "app"}
	step, output, runner := databaseStep(t, values)
	runner.On("sqitch").Fails(1, "")

	if err := step.initMigrations(); !errors.Is(err, ExitStatus(1)) ||
		output.String() != "Deploying changes to database app\n" {
		t.Fatalf("deploy failure: %v, printed %q", err, output)
	}

	// With --clean, a failed rebase falls back to a deploy, whose failure
	// fails the step.
	step, output, runner = databaseStep(t, values, "--clean")
	runner.On("sqitch").Fails(3, "")

	if err := step.initMigrations(); !errors.Is(err, ExitStatus(3)) {
		t.Errorf("clean: %v", err)
	}

	var operations []string

	for _, command := range runner.Calls {
		operations = append(operations, command.Arguments[9])
	}

	if !slices.Equal(operations, []string{"rebase", "deploy"}) ||
		output.String() != "Rebasing database app\n" {
		t.Errorf("ran %q, printed %q", runner.Lines(), output)
	}
}
