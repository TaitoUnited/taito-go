package database

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/TaitoUnited/taito-go/internal/process"
)

type Lifecycle struct {
	Operation           string
	Dialect             string
	MaintenanceDatabase string
}

func (request Lifecycle) Command(connection Connection) (process.Command, error) {
	name := connection.Name

	switch request.Dialect {
	case "postgres":
		if !validIdentifier(name) || len(name) > 63 {
			return process.Command{}, fmt.Errorf("invalid PostgreSQL database name %q", name)
		}

		admin := request.MaintenanceDatabase

		if admin == "" {
			admin = "postgres"
		}

		if !validIdentifier(admin) || strings.Contains(admin, "=") ||
			strings.HasPrefix(admin, "postgresql://") || strings.HasPrefix(admin, "postgres://") {
			return process.Command{}, fmt.Errorf("invalid PostgreSQL maintenance database %q", admin)
		}

		if admin == name && request.Operation != "kill" {
			return process.Command{}, fmt.Errorf("choose a maintenance database other than %q", name)
		}

		connection.Name = admin
		command := postgresScript(connection)
		create := "CREATE DATABASE " + postgresIdentifier(name)
		drop := "DROP DATABASE IF EXISTS " + postgresIdentifier(name)
		kill := terminateSessions(name)

		switch request.Operation {
		case "create":
			return command.With("-c", create), nil
		case "drop":
			return command.With("-c", kill, "-c", drop), nil
		case "recreate":
			return command.With("-c", kill, "-c", drop, "-c", create), nil
		case "kill":
			return command.With("-c", kill), nil
		}
	case "mysql":
		// MySQL has no statement that ends the sessions of one database.
		if request.Operation == "kill" {
			break
		}

		if !validMySQLDatabase(name) {
			return process.Command{}, fmt.Errorf("invalid MySQL database name %q", name)
		}

		if request.MaintenanceDatabase != "" {
			return process.Command{}, fmt.Errorf("a maintenance database is only supported for PostgreSQL")
		}

		connection.Name = "mysql"
		identifier := mysqlIdentifier(name)
		create := "CREATE DATABASE " + identifier
		drop := "DROP DATABASE IF EXISTS " + identifier
		query := map[string]string{"create": create, "drop": drop, "recreate": drop + "; " + create}[request.Operation]

		if query == "" {
			break
		}

		return clientCommand("mysql", "", "", nil, connection).With("--protocol=TCP", "--execute", query), nil
	}

	return process.Command{}, fmt.Errorf("database %s is unsupported for %s", request.Operation, request.Dialect)
}

func validIdentifier(name string) bool {
	return name != "" && utf8.ValidString(name) && strings.IndexFunc(name, unicode.IsControl) < 0
}

func postgresScript(connection Connection) process.Command {
	return clientCommand("postgres", "", "", nil, connection).With("-X", "-v", "ON_ERROR_STOP=1")
}

func postgresIdentifier(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

func terminateSessions(database string) string {
	literal := strings.NewReplacer("\\", "\\\\", "'", "''").Replace(database)
	return "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE pid <> pg_backend_pid() AND datname = E'" + literal + "'"
}
