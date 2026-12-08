package database

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/TaitoUnited/taito-go/internal/process"
)

// Roles creates the users of a database and the database with their
// privileges, by the conventions of Taito CLI 1.x: the manager owns the
// database and runs migrations, the application reads and writes data, and
// the viewer reads it.
type Roles struct {
	Dialect             string
	MaintenanceDatabase string
	// Admin creates the users, and for MySQL the database. Its Name is the
	// database to create.
	Admin Connection
	// Master gets the privileges of the manager on a PostgreSQL database.
	// It defaults to the user of Admin.
	Master string
	// Manager creates a PostgreSQL database.
	Manager Credentials
	// Application and Viewer are created when they name a user.
	Application Credentials
	Viewer      Credentials
}

// managed returns the users in the order they are created, with what each
// may do in a MySQL database.
func (roles Roles) managed() []mysqlRole {
	all := []mysqlRole{{roles.Manager, "ALL PRIVILEGES"}}

	if roles.Application.User != "" {
		all = append(all, mysqlRole{roles.Application, "ALL PRIVILEGES"})
	}

	if roles.Viewer.User != "" {
		all = append(all, mysqlRole{roles.Viewer, "SELECT"})
	}

	return all
}

func (roles Roles) validate(passwords bool) error {
	name := roles.Admin.Name

	switch roles.Dialect {
	case "postgres":
		if !legacyIdentifier.MatchString(name) || len(name) > 63 {
			return fmt.Errorf("invalid PostgreSQL database name %q for a database with managed users", name)
		}
	case "mysql":
		if !validMySQLDatabase(name) {
			return fmt.Errorf("invalid MySQL database name %q", name)
		}
	default:
		return fmt.Errorf("managed database users are unsupported for %s", roles.Dialect)
	}

	limit := map[string]int{"postgres": 63, "mysql": 32}[roles.Dialect]

	for _, role := range roles.managed() {
		if !validIdentifier(role.User) || utf8.RuneCountInString(role.User) > limit {
			return fmt.Errorf("invalid database user %q", role.User)
		}

		if !passwords {
			continue
		}

		if role.Password == "" || strings.ContainsRune(role.Password, 0) || !utf8.ValidString(role.Password) {
			return fmt.Errorf("the password of database user %q is empty or not text", role.User)
		}
	}

	return nil
}

// maintenance returns connection on the database that the statements on
// other databases run in.
func (roles Roles) maintenance(connection Connection) (Connection, error) {
	if roles.Dialect == "mysql" {
		connection.Name = "mysql"

		return connection, nil
	}

	admin := roles.MaintenanceDatabase

	if admin == "" {
		admin = "postgres"
	}

	if !legacyIdentifier.MatchString(admin) || admin == roles.Admin.Name {
		return Connection{}, fmt.Errorf("choose a valid PostgreSQL maintenance database other than %q", roles.Admin.Name)
	}

	connection.Name = admin

	return connection, nil
}

// manager returns the connection of the manager to the server of Admin.
func (roles Roles) manager() Connection {
	connection := roles.Admin
	connection.Credentials = roles.Manager

	return connection
}

// Users returns the command that creates the users, or gives existing ones
// their passwords, as Admin. The passwords are in its input, never in its
// arguments. Without passwords the command is for a plan: it has no input.
func (roles Roles) Users(passwords bool) (process.Command, error) {
	if err := roles.validate(passwords); err != nil {
		return process.Command{}, err
	}

	admin, err := roles.maintenance(roles.Admin)

	if err != nil {
		return process.Command{}, err
	}

	var sql strings.Builder

	if roles.Dialect == "mysql" {
		sql.WriteString("SET SESSION sql_mode = 'NO_BACKSLASH_ESCAPES';\n")

		for _, role := range roles.managed() {
			account, password := mysqlAccount(role.User), mysqlLiteral(role.Password)
			fmt.Fprintf(&sql, "CREATE USER IF NOT EXISTS %s IDENTIFIED BY %s WITH MAX_USER_CONNECTIONS 40;\n", account, password)
			fmt.Fprintf(&sql, "ALTER USER %s IDENTIFIED BY %s;\n", account, password)
		}

		command := mysqlScript(admin, sql.String(), true)

		if !passwords {
			command.Stdin = nil
		}

		return command, nil
	}

	for i, role := range roles.managed() {
		user := postgresIdentifier(role.User)
		options, limit, timeout := "", 40, "60s"

		switch {
		case i == 0:
			options, timeout = " CREATEDB", "10min"
		case role.User == roles.Viewer.User:
			limit = 20
		}

		fmt.Fprintf(&sql, "SELECT %s WHERE NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = %s) \\gexec\n",
			postgresLiteral("CREATE ROLE "+user), postgresLiteral(role.User))
		fmt.Fprintf(&sql, "ALTER ROLE %s WITH LOGIN PASSWORD %s%s CONNECTION LIMIT %d;\n", user, postgresLiteral(role.Password), options, limit)
		fmt.Fprintf(&sql, "ALTER ROLE %s SET statement_timeout = '%s';\n", user, timeout)
	}

	// The manager ends the sessions of the other users before it drops the
	// database. Not every administrator of a managed server may grant the
	// role, and the users are usable without it.
	fmt.Fprintf(&sql, "\\set ON_ERROR_STOP 0\nGRANT pg_signal_backend TO %s;\n", postgresIdentifier(roles.Manager.User))

	command := postgresScript(admin).With("-q", "-f", "-")

	if passwords {
		command.Stdin = strings.NewReader(sql.String())
	}

	return command, nil
}

// Create returns the command that creates the database and grants the
// users their privileges on it: as the manager for PostgreSQL, and as Admin
// for MySQL, where only an administrator may grant.
func (roles Roles) Create() (process.Command, error) {
	if err := roles.validate(false); err != nil {
		return process.Command{}, err
	}

	name := roles.Admin.Name

	if roles.Dialect == "mysql" {
		admin, _ := roles.maintenance(roles.Admin)
		pattern := mysqlIdentifier(strings.NewReplacer("_", "\\_", "%", "\\%").Replace(name))
		statements := []string{"CREATE DATABASE " + mysqlIdentifier(name)}

		for _, role := range roles.managed() {
			statements = append(statements, fmt.Sprintf("GRANT %s ON %s.* TO %s", role.privileges, pattern, mysqlAccount(role.User)))
		}

		return clientCommand("mysql", "", "", nil, admin).With("--protocol=TCP", "--execute", strings.Join(statements, "; ")), nil
	}

	manager, err := roles.maintenance(roles.manager())

	if err != nil {
		return process.Command{}, err
	}

	master := roles.Master

	if master == "" {
		master = roles.Admin.User
	}

	if !validIdentifier(master) {
		return process.Command{}, errors.New("configure masterUser, or the user of the database, for its privileges")
	}

	database := postgresIdentifier(name)
	owners := postgresIdentifier(roles.Manager.User)

	if master != roles.Manager.User {
		owners = postgresIdentifier(master) + ", " + owners
	}

	statements := []string{
		"CREATE DATABASE " + database,
		"ALTER DATABASE " + database + " SET statement_timeout = '60s'",
		"GRANT ALL PRIVILEGES ON DATABASE " + database + " TO " + owners,
		"REVOKE CONNECT ON DATABASE " + database + " FROM PUBLIC",
	}

	// The rest runs in the new database.
	inside := []string{
		"REVOKE ALL ON SCHEMA public FROM PUBLIC",
		"GRANT USAGE, CREATE ON SCHEMA public TO " + owners,
	}

	// What the manager creates later, such as in migrations, gets these
	// privileges.
	defaults := func(privileges, objects, users string) string {
		return "ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT " + privileges + " ON " + objects + " TO " + users
	}

	for _, objects := range []string{"TABLES", "SEQUENCES", "FUNCTIONS"} {
		inside = append(inside, defaults("ALL PRIVILEGES", objects, owners))
	}

	for _, reader := range []struct {
		user       string
		privileges []string
	}{
		{roles.Application.User, []string{"SELECT, INSERT, UPDATE, DELETE", "USAGE, SELECT", "EXECUTE"}},
		{roles.Viewer.User, []string{"SELECT"}},
	} {
		if reader.user == "" {
			continue
		}

		user := postgresIdentifier(reader.user)
		statements = append(statements, "GRANT CONNECT, TEMPORARY ON DATABASE "+database+" TO "+user)
		inside = append(inside, "GRANT USAGE ON SCHEMA public TO "+user)

		for i, privileges := range reader.privileges {
			inside = append(inside, defaults(privileges, []string{"TABLES", "SEQUENCES", "FUNCTIONS"}[i], user))
		}
	}

	command := postgresScript(manager)

	for _, statement := range statements {
		command = command.With("-c", statement)
	}

	command = command.With("-c", `\connect `+name)

	for _, statement := range inside {
		command = command.With("-c", statement)
	}

	return command, nil
}

// postgresLiteral quotes value as a PostgreSQL string constant.
func postgresLiteral(value string) string {
	return "E'" + strings.NewReplacer("\\", "\\\\", "'", "''").Replace(value) + "'"
}
