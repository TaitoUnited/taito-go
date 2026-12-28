package database

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/TaitoUnited/taito-go/internal/cliname"
	"github.com/TaitoUnited/taito-go/internal/process"
)

// Roles creates and drops the users of a database that Taito manages, by
// the conventions of Taito CLI (Bash): the manager owns the database and runs
// migrations, the application reads and writes data, and the viewer reads
// it. Grants gives them their privileges.
type Roles struct {
	Dialect             string
	MaintenanceDatabase string
	// Admin creates the users. Its Name is the database of the users.
	Admin Connection
	// Manager creates a PostgreSQL database.
	Manager Credentials
	// Application and Viewer are created when they name a user.
	Application Credentials
	Viewer      Credentials
	// PasswordLength is the shortest password that a user may get. Zero
	// accepts any password that is not empty.
	PasswordLength int
}

// managed returns the users in the order they are created.
func (roles Roles) managed() []Credentials {
	all := []Credentials{roles.Manager}

	if roles.Application.User != "" {
		all = append(all, roles.Application)
	}

	if roles.Viewer.User != "" {
		all = append(all, roles.Viewer)
	}

	return all
}

// Names returns the names of the users.
func (roles Roles) Names() []string {
	var names []string

	for _, role := range roles.managed() {
		names = append(names, role.User)
	}

	return names
}

func (roles Roles) validate(passwords bool) error {
	name := roles.Admin.Name

	switch roles.Dialect {
	case "postgres":
		if !legacyIdentifier.MatchString(name) || len(name) > 63 {
			return fmt.Errorf(
				"invalid PostgreSQL database name %q for a database with managed users",
				name,
			)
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

		if role.Password == "" || strings.ContainsRune(role.Password, 0) ||
			!utf8.ValidString(role.Password) {
			return fmt.Errorf("the password of database user %q is empty or not text", role.User)
		}

		if length := utf8.RuneCountInString(role.Password); length < roles.PasswordLength {
			return fmt.Errorf(
				"the password of database user %q has %d characters; give it at least %d, such as with '"+cliname.Command+" secret generate'",
				role.User,
				length,
				roles.PasswordLength,
			)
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

	admin, err := postgresMaintenance(roles.MaintenanceDatabase, roles.Admin.Name)

	if err != nil {
		return Connection{}, err
	}

	connection.Name = admin

	return connection, nil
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
		sql.WriteString(mysqlNoBackslashEscapes + ";\n")

		for _, role := range roles.managed() {
			if err := writeMySQLUser(&sql, role); err != nil {
				return process.Command{}, err
			}
		}

		command := mysqlScript(admin, sql.String(), true)

		if !passwords {
			command.Stdin = nil

			return command, nil
		}

		return command.WithSecretValues(roles.passwords()...), nil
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

		fmt.Fprintf(
			&sql,
			"SELECT %s WHERE NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = %s) \\gexec\n",
			postgresLiteral("CREATE ROLE "+user),
			postgresLiteral(role.User),
		)

		// The statement carries the SCRAM-SHA-256 verifier of the password,
		// which the server stores as it is, so that a server that logs the
		// statement, when log_statement is ddl or all or the statement
		// fails, records no password. A password that is not ASCII, whose
		// verifier the server derives after SASLprep, is refused.
		password := role.Password

		if passwords {
			verifier, ok, err := scramVerifier(role.Password)

			if err != nil {
				return process.Command{}, err
			}

			// A password that is not ASCII has no verifier that Taito can
			// compute, and would be plain text in the statement.
			if !ok {
				return process.Command{}, fmt.Errorf(
					"the password of database user %q has characters outside ASCII: "+
						"Taito sends PostgreSQL a verifier of the password, which it can "+
						"compute for ASCII only, so that no server log holds the password; "+
						"give the user an ASCII password, such as one of secret generate",
					role.User,
				)
			}

			password = verifier
		}

		fmt.Fprintf(
			&sql,
			"ALTER ROLE %s WITH LOGIN PASSWORD %s%s CONNECTION LIMIT %d;\n",
			user,
			postgresLiteral(password),
			options,
			limit,
		)
		fmt.Fprintf(&sql, "ALTER ROLE %s SET statement_timeout = '%s';\n", user, timeout)
	}

	// The manager ends the sessions of the other users before it drops the
	// database. Not every administrator of a managed server may grant the
	// role, and the users are usable without it.
	fmt.Fprintf(
		&sql,
		"\\set ON_ERROR_STOP 0\nGRANT pg_signal_backend TO %s;\n",
		postgresIdentifier(roles.Manager.User),
	)

	command := postgresScript(admin).With("-q", "-f", "-")

	if passwords {
		command.Stdin = strings.NewReader(sql.String())
		command = command.WithSecretValues(roles.passwords()...)
	}

	return command, nil
}

// passwords returns the passwords of the managed users, which a
// diagnostic of a command that sets them must not repeat.
func (roles Roles) passwords() [][]byte {
	var values [][]byte

	for _, role := range roles.managed() {
		values = append(values, []byte(role.Password))
	}

	return values
}

// DropUsers returns the command that drops the users, as Admin, for a
// database that is dropped already. A user that does not exist is skipped.
// PostgreSQL refuses to drop a user that owns objects or has privileges in
// another database, such as one that two environments share, and the
// command fails at that user.
func (roles Roles) DropUsers() (process.Command, error) {
	if err := roles.validate(false); err != nil {
		return process.Command{}, err
	}

	admin, err := roles.maintenance(roles.Admin)

	if err != nil {
		return process.Command{}, err
	}

	managed := roles.managed()
	slices.Reverse(managed)

	if roles.Dialect == "mysql" {
		accounts := make([]string, len(managed))

		for i, role := range managed {
			accounts[i] = mysqlAccount(role.User)
		}

		return clientCommand("mysql", "", "", nil, admin).With(
			"--protocol=TCP", "--execute",
			mysqlNoBackslashEscapes+"; DROP USER IF EXISTS "+strings.Join(accounts, ", "),
		), nil
	}

	command := postgresScript(admin)

	for _, role := range managed {
		command = command.With("-c", "DROP ROLE IF EXISTS "+postgresIdentifier(role.User))
	}

	return command, nil
}

// postgresLiteral quotes value as a PostgreSQL string constant.
func postgresLiteral(value string) string {
	return "E'" + strings.NewReplacer("\\", "\\\\", "'", "''").Replace(value) + "'"
}
