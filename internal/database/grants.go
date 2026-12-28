package database

import (
	"fmt"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/process"
)

// Grants gives the users of the roles of a database their privileges, by
// the conventions of Taito CLI (Bash), also when Taito does not create the
// users: the manager may do everything, the application reads and writes
// data, and the viewer reads it. A user that is not on the server is
// skipped with a note.
type Grants struct {
	Dialect             string
	MaintenanceDatabase string
	Locale              string
	// Connection creates the database, which its Name names, and grants the
	// privileges. Its user gets none: it owns the PostgreSQL database and
	// what it creates there, and is an administrator of MySQL.
	Connection Connection
	// Master gets the privileges of the manager on a PostgreSQL database.
	Master string
	// Manager, Application and Viewer are the users of the roles, or empty.
	Manager     string
	Application string
	Viewer      string
	// Connect are other users that may connect to a PostgreSQL database
	// that Restrict closes from everyone else.
	Connect []string
	// Restrict takes the right to connect to a PostgreSQL database, and to
	// use its public schema, from every user without a role.
	Restrict bool
	// Created are the users that are known to be on the server, because the
	// command before created them. MySQL grants to them without a check,
	// which takes the right to read the users.
	Created []string
}

// grantee is a user and the privileges it gets. Without schema the user
// may only connect to a PostgreSQL database.
type grantee struct {
	user string
	// database and schema are the PostgreSQL privileges on the database and
	// on its public schema.
	database, schema string
	// objects are the PostgreSQL privileges on the tables, the sequences
	// and the functions, in that order.
	objects []string
	// mysql are the privileges on a MySQL database.
	mysql string
}

// objectKinds are the kinds of grantee.objects.
var objectKinds = []string{"TABLES", "SEQUENCES", "FUNCTIONS"}

// grantees returns the users that get privileges, each once, with those of
// its first role.
func (grants Grants) grantees() []grantee {
	owner := grantee{
		database: "ALL PRIVILEGES",
		schema:   "USAGE, CREATE",
		objects:  []string{"ALL PRIVILEGES", "ALL PRIVILEGES", "ALL PRIVILEGES"},
		mysql:    "ALL PRIVILEGES",
	}
	application := grantee{
		database: "CONNECT, TEMPORARY",
		schema:   "USAGE",
		objects:  []string{"SELECT, INSERT, UPDATE, DELETE", "USAGE, SELECT", "EXECUTE"},
		mysql:    "ALL PRIVILEGES",
	}
	viewer := grantee{
		database: "CONNECT, TEMPORARY",
		schema:   "USAGE",
		objects:  []string{"SELECT"},
		mysql:    "SELECT",
	}

	seen := map[string]bool{"": true, grants.Connection.User: true}

	var all []grantee

	add := func(user string, role grantee) {
		if seen[user] {
			return
		}

		seen[user] = true
		role.user = user
		all = append(all, role)
	}

	if grants.Dialect == "postgres" {
		add(grants.Master, owner)
	}

	add(grants.Manager, owner)
	add(grants.Application, application)
	add(grants.Viewer, viewer)

	if grants.Dialect == "postgres" && grants.Restrict {
		for _, user := range grants.Connect {
			add(user, grantee{database: "CONNECT"})
		}
	}

	return all
}

// Empty tells that no user but that of the connection has a role.
func (grants Grants) Empty() bool {
	return len(grants.grantees()) == 0
}

// Command returns the command of an operation: create creates the database
// and grants the privileges, recreate also drops the database first, and
// users grants the privileges on a database that exists, and on what it
// holds. A privilege that a user has already is granted again without an
// error.
func (grants Grants) Command(operation string) (process.Command, error) {
	if !slices.Contains([]string{"create", "recreate", "users"}, operation) {
		return process.Command{}, fmt.Errorf("unknown operation %q on the privileges", operation)
	}

	for _, role := range grants.grantees() {
		if !validIdentifier(role.user) {
			return process.Command{}, fmt.Errorf("invalid database user %q", role.user)
		}
	}

	switch grants.Dialect {
	case "postgres":
		return grants.postgres(operation)
	case "mysql":
		return grants.mysql(operation)
	}

	return process.Command{}, fmt.Errorf("database users are unsupported for %s", grants.Dialect)
}

func (grants Grants) postgres(operation string) (process.Command, error) {
	connection := grants.Connection
	name := connection.Name
	maintenance, err := lifecycleMaintenance(grants.MaintenanceDatabase, name, operation)

	if err != nil {
		return process.Command{}, err
	}

	// \connect reads such a name as connection settings.
	if connectionString(name) {
		return process.Command{}, fmt.Errorf(
			"invalid PostgreSQL database name %q for a database with roles", name,
		)
	}

	database := postgresIdentifier(name)

	var statements []string

	if operation == "recreate" {
		statements = append(
			statements,
			terminateSessions(name),
			"DROP DATABASE IF EXISTS "+database,
		)
	}

	if operation != "users" {
		create, err := createPostgresDatabase(name, grants.Locale)

		if err != nil {
			return process.Command{}, err
		}

		statements = append(statements, create)
	}

	if grants.Restrict {
		statements = append(
			statements,
			"ALTER DATABASE "+database+" SET statement_timeout = '60s'",
		)
	}

	// The privileges in the public schema are granted inside the database.
	statements = append(statements, `\connect `+database)

	for _, role := range grants.grantees() {
		statements = append(statements, grants.postgresGrants(role, operation == "users"))
	}

	// The users of the roles have their own right to connect before
	// everyone loses it, so that none is locked out in between.
	if grants.Restrict {
		statements = append(statements,
			"REVOKE CONNECT ON DATABASE "+database+" FROM PUBLIC",
			"REVOKE ALL ON SCHEMA public FROM PUBLIC",
		)
	}

	connection.Name = maintenance
	command := postgresScript(connection)

	if operation != "users" {
		command = command.With(checkPostgresLocale(grants.Locale)...)
	}

	for _, statement := range statements {
		command = command.With("-c", statement)
	}

	return command, nil
}

// postgresGrants returns the statement that grants role its privileges in
// the database that it runs in, if the user is on the server. With
// existing the privileges reach the tables, sequences and functions that
// are there already.
func (grants Grants) postgresGrants(role grantee, existing bool) string {
	user := postgresIdentifier(role.user)
	statements := []string{
		"GRANT " + role.database + " ON DATABASE " +
			postgresIdentifier(grants.Connection.Name) + " TO " + user,
	}

	if role.schema != "" {
		statements = append(
			statements,
			"GRANT "+role.schema+" ON SCHEMA public TO "+user,
		)
	}

	defaults := func(owner string) []string {
		var all []string

		for i, privileges := range role.objects {
			all = append(all, "ALTER DEFAULT PRIVILEGES "+owner+"IN SCHEMA public GRANT "+
				privileges+" ON "+objectKinds[i]+" TO "+user)
		}

		return all
	}

	// What the user of the connection creates later, such as in
	// migrations, gets these privileges.
	statements = append(statements, defaults("")...)

	if existing {
		for i, privileges := range role.objects {
			statements = append(statements,
				"GRANT "+privileges+" ON ALL "+objectKinds[i]+" IN SCHEMA public TO "+user)
		}
	}

	// A manager that does not create the database may still run the
	// migrations. Only a member of its role may set what it grants.
	manager := grants.Manager
	body := strings.Join(statements, "; ") + "; "

	if len(role.objects) > 0 && manager != "" && manager != role.user &&
		manager != grants.Connection.User {
		body += fmt.Sprintf(
			"IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = %[1]s) THEN NULL; "+
				"ELSIF pg_has_role(%[1]s, 'USAGE') THEN %[2]s; "+
				"ELSE RAISE NOTICE 'user %% gets no privileges on what the manager %% creates: "+
				"user %% is not a member of the manager and may not grant them', %[3]s, %[1]s, current_user; "+
				"END IF; ",
			postgresLiteral(manager),
			strings.Join(defaults("FOR ROLE "+postgresIdentifier(manager)+" "), "; "),
			postgresLiteral(role.user),
		)
	}

	block := fmt.Sprintf(
		"BEGIN IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = %[1]s) THEN "+
			"RAISE NOTICE 'user %% is not on the server: skipped its privileges', %[1]s; RETURN; "+
			"END IF; %[2]sEND",
		postgresLiteral(role.user),
		body,
	)

	return "DO " + dollarQuoted(block)
}

// dollarQuoted quotes the body of a DO statement with a tag that the body
// does not contain.
func dollarQuoted(body string) string {
	tag := "$$"

	for i := 0; strings.Contains(body, tag); i++ {
		tag = fmt.Sprintf("$taito%d$", i)
	}

	return tag + " " + body + " " + tag
}

func (grants Grants) mysql(operation string) (process.Command, error) {
	connection := grants.Connection
	name := connection.Name

	if !validMySQLDatabase(name) {
		return process.Command{}, fmt.Errorf("invalid MySQL database name %q", name)
	}

	// The user names are string literals, which mysqlLiteral quotes for
	// this mode.
	statements := []string{mysqlNoBackslashEscapes}

	if operation == "recreate" {
		statements = append(statements, "DROP DATABASE IF EXISTS "+mysqlIdentifier(name))
	}

	if operation != "users" {
		statements = append(statements, "CREATE DATABASE "+mysqlIdentifier(name))
	}

	for _, role := range grants.grantees() {
		grant := mysqlGrant(role.mysql, name, role.user)

		if slices.Contains(grants.Created, role.user) {
			statements = append(statements, grant)

			continue
		}

		// MySQL has no condition outside a stored program, so that the
		// statement to run is chosen as text. An account has a row in
		// USER_PRIVILEGES even without privileges, which is hidden from a
		// user that may not read the accounts. Without the check, MariaDB
		// could create the user, without a password.
		note := "SELECT " + mysqlLiteral("user "+role.user+
			" is not on the server, or may not be seen: skipped its privileges") + " AS note"

		statements = append(
			statements,
			"SET @taito_grant = IF(EXISTS (SELECT 1 FROM information_schema.USER_PRIVILEGES WHERE GRANTEE = "+
				mysqlLiteral(
					mysqlAccount(role.user),
				)+"), "+
				mysqlLiteral(
					grant,
				)+", "+mysqlLiteral(
				note,
			)+")",
			"PREPARE taito_grant FROM @taito_grant",
			"EXECUTE taito_grant",
			"DEALLOCATE PREPARE taito_grant",
		)
	}

	connection.Name = "mysql"

	return clientCommand("mysql", "", "", nil, connection).With(
		"--protocol=TCP", "--execute", strings.Join(statements, "; "),
	), nil
}
