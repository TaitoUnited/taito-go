package database

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/workload"
)

type MySQLProvision struct {
	Connection
	ProjectScripts string
	Manager        Credentials
	Application    Credentials
	Viewer         Credentials
	Runner         process.Runner
	Streams        process.IO
}

func (request MySQLProvision) steps(action string) ([]process.Command, error) {
	if request.Host == "" || request.User == "" {
		return nil, errors.New("configure the MySQL host and user for database management")
	}

	if _, err := workload.ParseTCPPort(request.Port); err != nil {
		return nil, err
	}

	if !validMySQLDatabase(request.Name) {
		return nil, fmt.Errorf("invalid MySQL database name %q", request.Name)
	}

	actions := []string{action}

	if action == "recreate" {
		actions = []string{"drop-users", "drop", "create-users", "create"}
	}

	admin := request.Connection
	admin.Name = "mysql"

	var steps []process.Command

	for _, action := range actions {
		script, override, err := request.script(action)

		if err != nil {
			return nil, err
		}

		steps = append(steps, mysqlScript(admin, script, !override))

		if action == "create" {
			init, err := sqlScripts(request.ProjectScripts, "", "db.sql")

			if err != nil {
				return nil, err
			}

			if init != "" {
				data, err := os.ReadFile(init)

				if err != nil {
					return nil, fmt.Errorf("read MySQL initialization script: %w", err)
				}

				steps = append(steps, mysqlScript(request.Connection, string(data), false))
			}
		}
	}

	return steps, nil
}

// Run runs the steps of action.
func (request MySQLProvision) Run(ctx context.Context, action string) error {
	steps, err := request.steps(action)

	if err != nil {
		return err
	}

	return process.RunAll(ctx, request.Runner, steps, request.Streams)
}

func mysqlScript(connection Connection, sql string, binary bool) process.Command {
	command := clientCommand(
		"mysql",
		"",
		"",
		nil,
		connection,
	).With("--protocol=TCP", "--batch", "--skip-force")

	if binary {
		command = command.With("--binary-mode")
	}

	command.Stdin = strings.NewReader(sql)

	return command
}

func validMySQLDatabase(name string) bool {
	return validIdentifier(name) && utf8.RuneCountInString(name) <= 64 &&
		!strings.ContainsAny(name, "\\/.")
}

func mysqlIdentifier(name string) string {
	return "`" + strings.ReplaceAll(name, "`", "``") + "`"
}

func (request MySQLProvision) script(action string) (string, bool, error) {
	switch action {
	case "create", "drop", "create-users", "drop-users":
	default:
		return "", false, fmt.Errorf("unknown MySQL management operation %q", action)
	}

	roles := []mysqlRole{
		{request.Application, "ALL PRIVILEGES"},
		{request.Viewer, "SELECT"},
		{request.Manager, "ALL PRIVILEGES"},
	}

	if action != "drop" {
		if err := validateMySQLRoles(roles, request.User, action == "create-users"); err != nil {
			return "", false, err
		}
	}

	if action == "drop" && !validMySQLDatabase(request.Name+"old") {
		return "", false, errors.New("database name is too long to address the legacy old database")
	}

	override, err := sqlScripts(request.ProjectScripts, "", action+".sql")

	if err != nil {
		return "", false, err
	}

	if override != "" {
		data, err := os.ReadFile(override)

		if err != nil {
			return "", false, fmt.Errorf("read MySQL project override: %w", err)
		}

		return request.overrideVariables(action) + string(data), true, nil
	}

	return request.defaultSQL(roles, action), false, nil
}

// mysqlRole is a managed MySQL user and the privileges it gets on the
// database.
type mysqlRole struct {
	Credentials
	privileges string
}

// mysqlNoBackslashEscapes makes a backslash in a string literal of the
// session an ordinary character, as mysqlLiteral expects.
const mysqlNoBackslashEscapes = "SET SESSION sql_mode = 'NO_BACKSLASH_ESCAPES'"

// grant returns the statement that grants role its privileges on database.
// The pattern escapes _ and %, which would otherwise match other databases.
func (role mysqlRole) grant(database string) string {
	pattern := mysqlIdentifier(strings.NewReplacer("_", "\\_", "%", "\\%").Replace(database))

	return fmt.Sprintf("GRANT %s ON %s.* TO %s", role.privileges, pattern, mysqlAccount(role.User))
}

// writeMySQLUser writes the statements that create the user of
// credentials, or give an existing one its password, to sql; they run
// after mysqlNoBackslashEscapes. The password is plain text in them: the
// server rewrites it out of its general, slow and binary logs, but not
// with --log-raw, and an audit plugin or a proxy in between may see it.
func writeMySQLUser(sql *strings.Builder, credentials Credentials) {
	account, password := mysqlAccount(credentials.User), mysqlLiteral(credentials.Password)
	fmt.Fprintf(
		sql,
		"CREATE USER IF NOT EXISTS %s IDENTIFIED BY %s WITH MAX_USER_CONNECTIONS 40;\n",
		account,
		password,
	)
	fmt.Fprintf(sql, "ALTER USER %s IDENTIFIED BY %s;\n", account, password)
}

func validateMySQLRoles(roles []mysqlRole, admin string, passwords bool) error {
	seen := map[string]bool{admin: true}

	for _, role := range roles {
		if !validIdentifier(role.User) || utf8.RuneCountInString(role.User) > 32 ||
			seen[role.User] {
			return fmt.Errorf("invalid managed MySQL user %q", role.User)
		}

		seen[role.User] = true

		if passwords &&
			(len(role.Password) < 20 || strings.ContainsRune(role.Password, 0) || !utf8.ValidString(role.Password)) {
			return fmt.Errorf(
				"configure a valid password of at least 20 characters for MySQL user %q",
				role.User,
			)
		}
	}

	return nil
}

func (request MySQLProvision) defaultSQL(roles []mysqlRole, action string) string {
	database := mysqlIdentifier(request.Name)

	var sql strings.Builder

	sql.WriteString(mysqlNoBackslashEscapes + ";\n")

	switch action {
	case "create":
		fmt.Fprintf(&sql, "CREATE DATABASE %s;\n", database)

		for _, role := range roles {
			sql.WriteString(role.grant(request.Name) + ";\n")
		}
	case "drop":
		fmt.Fprintf(
			&sql,
			"DROP DATABASE IF EXISTS %s;\nDROP DATABASE IF EXISTS %s;\n",
			database,
			mysqlIdentifier(request.Name+"old"),
		)
	case "create-users":
		for _, role := range roles {
			writeMySQLUser(&sql, role.Credentials)
		}
	case "drop-users":
		for _, role := range roles {
			fmt.Fprintf(&sql, "DROP USER IF EXISTS %s;\n", mysqlAccount(role.User))
		}
	}

	return sql.String()
}

func mysqlLiteral(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}

func mysqlAccount(user string) string {
	return mysqlLiteral(user) + "@'%'"
}

func (request MySQLProvision) overrideVariables(action string) string {
	type variable struct{ name, value string }

	values := []variable{
		{"database", request.Name},
		{"databaseold", request.Name + "old"},
		{"dbusermaster", request.User},
		{"dbusermgr", request.Manager.User},
		{"dbuserapp", request.Application.User},
		{"dbuserviewer", request.Viewer.User},
	}

	if action == "create-users" {
		values = append(values,
			variable{"passwordmgr", request.Manager.Password},
			variable{"passwordapp", request.Application.Password},
			variable{"passwordviewer", request.Viewer.Password},
		)
	}

	var sql strings.Builder

	for _, field := range values {
		fmt.Fprintf(&sql, "SET @%s=CONVERT(X'%x' USING utf8mb4);\n", field.name, field.value)
	}

	return sql.String()
}
