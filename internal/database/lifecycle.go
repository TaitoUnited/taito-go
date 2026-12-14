package database

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/TaitoUnited/taito-go/internal/process"
)

// Lifecycle creates, drops or recreates a database, or ends its sessions,
// or with the operation "exists" prints 1 when the database exists and
// nothing when it does not.
type Lifecycle struct {
	Operation           string
	Dialect             string
	MaintenanceDatabase string
}

// Commands returns the commands of the operation on the database of
// connection. It is Command, except for kill on MySQL: MySQL has no
// statement that ends the sessions of one database, so one command lists
// them and another kills them; RunMySQLKill runs the two.
func (request Lifecycle) Commands(connection Connection) ([]process.Command, error) {
	if request.Dialect != "mysql" || request.Operation != "kill" {
		command, err := request.Command(connection)

		return []process.Command{command}, err
	}

	name := connection.Name

	if !validMySQLDatabase(name) {
		return nil, fmt.Errorf("invalid MySQL database name %q", name)
	}

	if request.MaintenanceDatabase != "" {
		return nil, fmt.Errorf("a maintenance database is only supported for PostgreSQL")
	}

	connection.Name = "mysql"
	// The name is a string literal of a session without backslash escapes.
	list := clientCommand(
		"mysql",
		"",
		"",
		nil,
		connection,
	).With("--protocol=TCP", "--batch", "--skip-column-names",
		"--execute", mysqlNoBackslashEscapes+"; SELECT ID FROM information_schema.PROCESSLIST WHERE DB = "+mysqlLiteral(name)+" ORDER BY ID")
	// --force goes on when a session has ended since it was listed.
	kill := clientCommand(
		"mysql",
		"",
		"",
		nil,
		connection,
	).With("--protocol=TCP", "--force", "--execute", MySQLSessionsPlaceholder)

	return []process.Command{list, kill}, nil
}

// MySQLSessionsPlaceholder is the argument of the command that kills the
// sessions of a MySQL database that RunMySQLKill replaces with a KILL
// statement for each session that the command before it lists. Plans show
// it as it is.
const MySQLSessionsPlaceholder = "KILL CONNECTION SESSION_ID"

// RunMySQLKill runs the commands of a MySQL kill from Lifecycle.Commands:
// list prints the ID of each session, and kill gets a KILL statement for
// each in place of MySQLSessionsPlaceholder. Without sessions it runs only
// list.
func RunMySQLKill(
	ctx context.Context,
	runner process.Runner,
	streams process.IO,
	list, kill process.Command,
) error {
	output, err := process.Use(runner).Output(ctx, list, streams.Stderr)

	if err != nil {
		return err
	}

	var statements []string

	for _, line := range strings.Fields(string(output)) {
		if _, err := strconv.ParseUint(line, 10, 64); err != nil {
			return fmt.Errorf("unexpected session ID %q from the MySQL server", line)
		}

		statements = append(statements, "KILL CONNECTION "+line)
	}

	if streams.Stderr != nil {
		fmt.Fprintf(streams.Stderr, "Ending %d sessions of the database.\n", len(statements))
	}

	if len(statements) == 0 {
		return nil
	}

	kill.Arguments = slices.Clone(kill.Arguments)

	for i, argument := range kill.Arguments {
		if argument == MySQLSessionsPlaceholder {
			kill.Arguments[i] = strings.Join(statements, "; ")
		}
	}

	return process.Use(runner).Run(ctx, kill, streams)
}

// Command returns the command of the operation on the database of
// connection. MySQL has no single command for kill; see Commands.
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
			return process.Command{}, fmt.Errorf(
				"invalid PostgreSQL maintenance database %q",
				admin,
			)
		}

		if admin == name && request.Operation != "kill" {
			return process.Command{}, fmt.Errorf(
				"choose a maintenance database other than %q",
				name,
			)
		}

		connection.Name = admin
		command := postgresScript(connection)
		create := "CREATE DATABASE " + postgresIdentifier(name)
		drop := "DROP DATABASE IF EXISTS " + postgresIdentifier(name)
		kill := terminateSessions(name)

		switch request.Operation {
		case "exists":
			return command.With(
				"--tuples-only", "--no-align",
				"-c", "SELECT 1 FROM pg_database WHERE datname = "+postgresLiteral(name),
			), nil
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
		// MySQL has no statement that ends the sessions of one database:
		// see Commands.
		if request.Operation == "kill" {
			break
		}

		if !validMySQLDatabase(name) {
			return process.Command{}, fmt.Errorf("invalid MySQL database name %q", name)
		}

		if request.MaintenanceDatabase != "" {
			return process.Command{}, fmt.Errorf(
				"a maintenance database is only supported for PostgreSQL",
			)
		}

		connection.Name = "mysql"

		// The name is a string literal of a session without backslash
		// escapes.
		if request.Operation == "exists" {
			return clientCommand(
					"mysql",
					"",
					"",
					nil,
					connection,
				).With(
					"--protocol=TCP", "--batch", "--skip-column-names", "--execute",
					mysqlNoBackslashEscapes+"; SELECT 1 FROM information_schema.SCHEMATA WHERE SCHEMA_NAME = "+
						mysqlLiteral(
							name,
						),
				),
				nil
		}

		identifier := mysqlIdentifier(name)
		create := "CREATE DATABASE " + identifier
		drop := "DROP DATABASE IF EXISTS " + identifier
		query := map[string]string{"create": create, "drop": drop, "recreate": drop + "; " + create}[request.Operation]

		if query == "" {
			break
		}

		return clientCommand(
				"mysql",
				"",
				"",
				nil,
				connection,
			).With("--protocol=TCP", "--execute", query),
			nil
	}

	return process.Command{}, fmt.Errorf(
		"database %s is unsupported for %s",
		request.Operation,
		request.Dialect,
	)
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
