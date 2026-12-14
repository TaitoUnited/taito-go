package bridge

import (
	"cmp"
	"errors"

	"github.com/TaitoUnited/taito-go/internal/database"
	"github.com/TaitoUnited/taito-go/internal/process"
)

// The steps of the postgres-db and mysql-db plugins. The plugins share their
// structure; databaseDialect holds what differs.

type databaseDialect struct {
	plugin string // the plugin, such as postgres-db
	kind   string // the database_type of its databases
	name   string // the dialect of database.Request, also used in prompts
	admin  string // the default administrator
}

var (
	postgresDialect = databaseDialect{
		plugin: "postgres-db",
		kind:   "pg",
		name:   "postgres",
		admin:  "postgres",
	}
	mysqlDialect = databaseDialect{
		plugin: "mysql-db",
		kind:   "mysql",
		name:   "mysql",
		admin:  "root",
	}
)

// databaseSteps are the steps of the database plugins.
func databaseSteps() []commandStep {
	pg, my := postgresDialect, mysqlDialect

	var steps []commandStep

	for _, d := range []databaseDialect{pg, my} {
		steps = append(
			steps,
			newStep("db-connect", d.plugin, "db.connect", 50,
				"Connect to the database", d.client("connect")).when(d.applies),
			newStep("db-dump", d.plugin, "db.dump", 50,
				"Dump the database to a file", d.client("dump")).when(d.applies),
			newStep("db-import", d.plugin, "db.import", 50,
				"Import a file to the database", d.client("import")).when(d.applies),
			newStep("env-apply-continue", d.plugin, "databases.create", 50,
				"Create the databases and their users", d.createDatabases),
			newStep("env-destroy", d.plugin, "databases.delete", 50,
				"Delete the databases and their users", d.deleteDatabases),
			newStep("secret-rotate", d.plugin, "passwords.set", 50,
				"Set the changed passwords of the database users", d.rotatePasswords),
		)
	}

	return append(
		steps,
		newStep("db-create", pg.plugin, "db.create", 50,
			"Create the database", postgresChange("Create", "create")).when(pg.applies),
		newStep("db-drop", pg.plugin, "db.drop", 50,
			"Delete the database", postgresChange("Delete", "drop")).when(pg.applies),
		newStep("db-kill", pg.plugin, "sessions.kill", 50,
			"Disconnect the sessions of the database",
			(nativeStep).killPostgresSessions).when(pg.applies),
		// On local environments the database container is just deleted.
		newStep("db-recreate", pg.plugin, "db.recreate", 50,
			"Recreate the database", postgresChange("Recreate", "recreate")).
			when(func(step nativeStep) bool { return step.getenv("taito_env") != "local" && pg.applies(step) }),
		newStep("db-restore", pg.plugin, "db.restore", 50,
			"Restore the database from a dump", pg.client("restore")).when(pg.applies),
		newStep("db-status", pg.plugin, "sessions.list", 50,
			"List the sessions of the database", pg.client("status")).when(pg.applies),
		newStep("db-recreate", my.plugin, "databases.recreate", 50,
			"Recreate the databases and their users", my.recreateDatabases),
	)
}

// applies reports whether the database of step has the dialect. Databases
// without a type match both dialects.
func (d databaseDialect) applies(step nativeStep) bool {
	kind := step.getenv("database_type")
	return kind == "" || kind == d.kind
}

// client runs the database client for operation.
// connect takes an optional username and client options, optionally after
// --; status takes an optional username; dump, import and restore take a
// file, an optional username and client options after --.
func (d databaseDialect) client(operation string) nativeHandler {
	return func(step nativeStep) error {
		if operation == "status" && len(step.args) > 1 {
			return step.usageError("db status[:TARGET][:ENV] [USERNAME]", step.args[1:])
		}

		request, err := database.Parse(append([]string{d.name, operation}, step.args...))

		if err != nil {
			return err
		}

		return step.runDatabaseClient(request)
	}
}

func (step nativeStep) runDatabaseClient(request database.Request) error {
	if request.Username == "" &&
		(request.Dialect != "mysql" || request.Operation != "dump" || step.getenv("taito_env") != "local") {
		step = step.exposeDatabaseUsers()
	}

	connection := step.databaseConnection(request)

	if request.Operation == "kill" {
		kill := database.Lifecycle{
			Dialect:             "postgres",
			Operation:           "kill",
			MaintenanceDatabase: step.getenv("database_master_database"),
		}
		command, err := kill.Command(connection)

		if err != nil {
			return err
		}

		return step.run(command)
	}

	request.Runner, request.Streams = step.runner, step.interactiveStreams()

	return statusOf(request.Run(step.ctx, connection))
}

// eachDatabase runs fn for the target, or for every database, that has the
// dialect, like the database loops of the Bash hooks. With created, it
// skips the databases whose database_create is false.
func (d databaseDialect) eachDatabase(
	step nativeStep,
	created bool,
	fn func(nativeStep) error,
) error {
	for _, target := range targetDatabases(step.getenv) {
		db := step.forDatabase(target)

		if created && db.getenv("database_create") == "false" || !d.applies(db) {
			continue
		}

		if err := fn(db); err != nil {
			return err
		}
	}

	return nil
}

// terminalInput reports whether the input of a step is a terminal. Tests
// replace it.
var terminalInput = process.IsTerminal

// confirmDatabaseChange asks to confirm a change of the database unless
// --yes is given. Without a terminal the fallback holds, and a change that
// defaults to no requires --yes. It reports false when the user declines.
func (step nativeStep) confirmDatabaseChange(prompt string, fallback reply) (bool, error) {
	if step.hasArg("--yes") {
		return true, nil
	}

	if step.ci() || !terminalInput(step.stdin()) {
		if fallback == defaultYes {
			return true, nil
		}

		step.eprintln("ERROR: Pass --yes to confirm this database change in noninteractive mode.")

		return false, ExitStatus(2)
	}

	var status ExitStatus

	if err := step.confirm(prompt, fallback); errors.As(err, &status) && status == 130 {
		return false, nil
	} else if err != nil {
		return false, err
	}

	return true, nil
}

// asAdministrator returns step as the administrator of the database server,
// telling where to find the password. MySQL clients get the password in
// MYSQL_PWD.
func (d databaseDialect) asAdministrator(step nativeStep) nativeStep {
	user := cmp.Or(step.getenv("database_master_username"), d.admin)
	step.println(
		"HINT: You can get the "+user+" user password from:",
		step.getenv("database_master_password_hint"),
	)
	step = step.withValues(map[string]string{"database_username": user})

	if d == mysqlDialect {
		step = step.withMySQLPassword()
	}

	return step
}

// provision runs the management actions on the database server with the
// SQL files of the plugin and the project.
func (d databaseDialect) provision(step nativeStep, actions ...string) error {
	for _, action := range actions {
		var err error

		if d == postgresDialect {
			err = step.provisionPostgres(action)
		} else {
			err = step.provisionMySQL(action)
		}

		if err != nil {
			return err
		}
	}

	return nil
}

func (step nativeStep) provisionPostgres(action string) error {
	if action != "drop-users" {
		step = step.exposeDatabaseUsers()
	}

	request := step.postgresProvision(action)
	request.Environment = step.postgresSSL()
	request.Runner, request.Streams = step.runner, step.interactiveStreams()

	return statusOf(request.Run(step.ctx, action))
}

func (step nativeStep) provisionMySQL(action string) error {
	if action == "create-users" || action == "recreate" {
		step = step.exposeDatabaseUsers()
	}

	request := step.mysqlProvision()
	request.MySQLTLS = step.mysqlTLS()
	request.Runner, request.Streams = step.runner, step.interactiveStreams()

	return statusOf(request.Run(step.ctx, action))
}

// createDatabases creates the databases and their users of a remote
// environment.
func (d databaseDialect) createDatabases(step nativeStep) error {
	if step.getenv("taito_env") == "local" {
		step.println("Skipping database create for local environment")
		return nil
	}

	step.println("Creating database(s)")

	return d.eachDatabase(step, true, func(db nativeStep) error {
		name := db.getenv("database_name")

		if ok, err := db.confirmDatabaseChange(
			"Create "+d.name+" database "+name,
			defaultYes,
		); !ok {
			return err
		}

		if err := d.provision(d.asAdministrator(db), "create-users", "create"); err != nil {
			return err
		}

		db.println("Created database " + name)

		return nil
	})
}

// deleteDatabases deletes the databases and their users of a remote
// environment.
func (d databaseDialect) deleteDatabases(step nativeStep) error {
	if step.getenv("taito_env") == "local" {
		return nil
	}

	step.println(
		"TIP: If connection fails, your db proxy connection might have dropped. In such",
		"case, run '"+commandName()+" env destroy:"+step.getenv(
			"taito_env",
		)+"' again, and skip the steps already executed",
		"previously.",
	)

	return d.eachDatabase(step, true, func(db nativeStep) error {
		if ok, err := db.confirmDatabaseChange(
			"Delete "+d.name+" database "+db.getenv("database_name"),
			defaultNo,
		); !ok {
			return err
		}

		return d.provision(d.asAdministrator(db), "drop", "drop-users")
	})
}

// rotatePasswords sets the changed passwords of the database users of a
// remote environment.
func (d databaseDialect) rotatePasswords(step nativeStep) error {
	if step.getenv("taito_env") == "local" {
		return nil
	}

	return d.eachDatabase(step, false, func(db nativeStep) error {
		db = db.exposeDatabaseUsers()

		if db.getenv("database_build_password_changed") == "" &&
			db.getenv("database_app_password_changed") == "" &&
			db.getenv("database_viewer_password_changed") == "" {
			return nil
		}

		name := db.getenv("database_name")

		if !db.confirmed("Set new passwords for "+d.name+" database "+name, defaultYes) {
			return nil
		}

		db = d.asAdministrator(db)

		if err := d.provision(db, "create-users"); err != nil {
			return err
		}

		db.println("Altered database user passwords for database " + name)

		return nil
	})
}

// withMySQLPassword returns step with the password of database_username in
// MYSQL_PWD: from MYSQL_PWD, the
// USER_password variable, or a prompt that the chain asks once per account.
// Without an answer the client asks the password itself (-p).
func (step nativeStep) withMySQLPassword() nativeStep {
	if step.getenv("MYSQL_PWD") != "" {
		return step
	}

	user := internalUser(step.getenv("database_username"))
	account := user + "@" + step.getenv("database_host") + ":" + step.getenv("database_port")
	password := step.getenv(user + "_password")

	if password == "" && step.state != nil {
		password = step.state.passwords[account]
	}

	if password == "" {
		step.println("Password for user " + step.getenv("database_username") + ":")
		password = step.readHiddenLine()

		if step.state != nil && password != "" {
			step.state.passwords[account] = password
		}
	}

	return step.withValues(map[string]string{"MYSQL_PWD": password})
}

// killPostgresSessions disconnects the other sessions of the database.
func (step nativeStep) killPostgresSessions() error {
	if ok, err := step.confirmDatabaseChange(
		"Disconnect sessions from postgres database "+step.getenv("database_name"),
		defaultNo,
	); !ok {
		return err
	}

	username := ""

	for _, arg := range step.args {
		if arg != "--yes" {
			username = arg
			break
		}
	}

	request, err := database.Parse([]string{"postgres", "kill", username})

	if err != nil {
		return err
	}

	return step.runDatabaseClient(request)
}

// postgresChange confirms and runs a management action on the database.
func postgresChange(verb, action string) nativeHandler {
	return func(step nativeStep) error {
		if ok, err := step.confirmDatabaseChange(
			verb+" postgres database "+step.getenv("database_name"),
			defaultNo,
		); !ok {
			return err
		}

		return postgresDialect.provision(step, action)
	}
}

// recreateDatabases recreates the MySQL databases and their users of a
// remote environment.
func (d databaseDialect) recreateDatabases(step nativeStep) error {
	if step.getenv("taito_env") == "local" {
		step.println("Skipping database recreate for local environment")
		return nil
	}

	step.println("Creating database(s)")

	return d.eachDatabase(step, true, func(db nativeStep) error {
		name := db.getenv("database_name")

		if ok, err := db.confirmDatabaseChange(
			"Recreate "+d.name+" database "+name,
			defaultNo,
		); !ok {
			return err
		}

		if err := d.provision(d.asAdministrator(db), "recreate"); err != nil {
			return err
		}

		db.println("Created database " + name)

		return nil
	})
}
