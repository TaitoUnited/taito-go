package database

import (
	"slices"
	"strings"
	"testing"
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
			connection := Connection{Host: "db", Port: "15432", Name: test.database, Credentials: Credentials{User: "admin"}}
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

			if test.dialect == "postgres" && !slices.Contains(command.Arguments, "ON_ERROR_STOP=1") {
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
