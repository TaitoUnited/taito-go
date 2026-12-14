package database

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

func TestLifecycleCommands(t *testing.T) {
	for _, test := range []struct {
		operation, dialect, database string
		statements                   []string
	}{
		{"create", "postgres", "name", []string{`CREATE DATABASE "name"`}},
		{"drop", "postgres", "odd'quote", []string{`datname = E'odd''quote'`, `DROP DATABASE IF EXISTS "odd'quote"`}},
		{"recreate", "postgres", `db"name`, []string{`datname = E'db"name'`, `DROP DATABASE IF EXISTS "db""name"`, `CREATE DATABASE "db""name"`}},
		{"kill", "postgres", "other", []string{`datname = E'other'`}},
		{"create", "mysql", "shop", []string{"CREATE DATABASE `shop`"}},
		{"drop", "mysql", "shop", []string{"DROP DATABASE IF EXISTS `shop`"}},
		{"recreate", "mysql", "table`name", []string{"DROP DATABASE IF EXISTS `table``name`; CREATE DATABASE `table``name`"}},
	} {
		t.Run(test.dialect+"/"+test.operation, func(t *testing.T) {
			connection := Connection{
				Host:        "db",
				Port:        "15432",
				Name:        test.database,
				Credentials: Credentials{User: "admin"},
			}
			request := Lifecycle{Dialect: test.dialect, Operation: test.operation}
			command, err := request.Command(connection)

			if err != nil {
				t.Fatal(err)
			}

			var sql []string

			for i, arg := range command.Arguments {
				if arg == "-c" || arg == "--execute" {
					sql = append(sql, command.Arguments[i+1])
				}
			}

			if len(sql) != len(test.statements) {
				t.Fatalf("SQL: %v", sql)
			}

			for i, statement := range test.statements {
				if !strings.Contains(sql[i], statement) {
					t.Errorf("statement %d = %q, want %q", i, sql[i], statement)
				}
			}

			if test.dialect == "postgres" &&
				!slices.Contains(command.Arguments, "ON_ERROR_STOP=1") {
				t.Fatalf("psql may continue after an error: %v", command.Arguments)
			}
		})
	}
}

func TestLifecycleRejectsUnsafeMaintenanceTarget(t *testing.T) {
	for _, admin := range []string{"postgres://other", "host=elsewhere", "target"} {
		request := Lifecycle{Dialect: "postgres", Operation: "drop", MaintenanceDatabase: admin}

		if _, err := request.Command(Connection{Name: "target"}); err == nil {
			t.Errorf("accepted maintenance database %q", admin)
		}
	}
}

func TestLifecycleRejectsWhatADialectLacks(t *testing.T) {
	for _, operation := range []string{"kill", "vacuum"} {
		request := Lifecycle{Dialect: "mysql", Operation: operation}

		if _, err := request.Command(Connection{Name: "shop"}); err == nil {
			t.Errorf("accepted %s for MySQL", operation)
		}
	}
}

func TestMySQLKillListsAndKillsTheSessions(t *testing.T) {
	request := Lifecycle{Dialect: "mysql", Operation: "kill"}
	connection := Connection{
		Host:        "db",
		Port:        "3306",
		Name:        "it's",
		Credentials: Credentials{User: "root", Password: "pw"},
	}
	commands, err := request.Commands(connection)

	if err != nil || len(commands) != 2 {
		t.Fatalf("commands: %v %v", commands, err)
	}

	list, kill := commands[0], commands[1]

	if got := list.Arguments[len(list.Arguments)-1]; !strings.Contains(got, "WHERE DB = 'it''s'") ||
		!slices.Contains(list.Arguments, "--skip-column-names") {
		t.Errorf("list: %v", list.Arguments)
	}

	if !slices.Contains(kill.Arguments, MySQLSessionsPlaceholder) ||
		!slices.Contains(kill.Arguments, "--force") {
		t.Errorf("kill: %v", kill.Arguments)
	}

	runner := &processtest.Runner{}
	runner.On("mysql").Returns("12\n15\n").Once()

	var stderr strings.Builder

	if err := RunMySQLKill(
		context.Background(),
		runner,
		process.IO{Stderr: &stderr},
		list,
		kill,
	); err != nil {
		t.Fatal(err)
	}

	if len(runner.Calls) != 2 ||
		runner.Calls[1].Arguments[len(runner.Calls[1].Arguments)-1] != "KILL CONNECTION 12; KILL CONNECTION 15" {
		t.Fatalf("calls: %s", runner.Text())
	}

	if !strings.Contains(stderr.String(), "Ending 2 sessions") ||
		!slices.Contains(kill.Arguments, MySQLSessionsPlaceholder) {
		t.Errorf("stderr %q, kill changed: %v", stderr.String(), kill.Arguments)
	}

	// Without sessions nothing is killed; an unexpected answer fails.
	for output, fails := range map[string]bool{"": false, "12; DROP": true} {
		runner := &processtest.Runner{}
		runner.On("mysql").Returns(output)

		if err := RunMySQLKill(
			context.Background(),
			runner,
			process.IO{},
			list,
			kill,
		); (err != nil) != fails ||
			len(runner.Calls) != 1 {
			t.Errorf("output %q: %v: %s", output, err, runner.Text())
		}
	}
}

func TestMySQLStatusListsTheSessions(t *testing.T) {
	request, err := Parse([]string{"mysql", "status"})

	if err != nil {
		t.Fatal(err)
	}

	command := request.Command(
		Connection{
			Host:        "db",
			Port:        "3306",
			Name:        "shop",
			Credentials: Credentials{User: "app", Password: "pw"},
		},
	)

	if got := command.Arguments[len(command.Arguments)-1]; !strings.Contains(
		got,
		"information_schema.PROCESSLIST",
	) ||
		!slices.Contains(command.Arguments, "--table") {
		t.Errorf("status: %v", command.Arguments)
	}
}
