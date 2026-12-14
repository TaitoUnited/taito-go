package bridge

import (
	"cmp"
	"path/filepath"
	"slices"

	"github.com/TaitoUnited/taito-go/internal/database"
	"github.com/TaitoUnited/taito-go/internal/process"
)

// The steps of the sqitch-db plugin, which migrates the databases with
// Sqitch.

func sqitchSteps() []commandStep {
	return []commandStep{
		newStep(
			"db-add",
			"sqitch-db",
			"migration.add",
			50,
			"Add a database migration",
			func(step nativeStep) error {
				return step.sqitch("add", step.args...)
			},
		),
		newStep("db-deploy", "sqitch-db", "migrations.deploy", 50,
			"Deploy the database migrations", (nativeStep).deployMigrations),
		newStep(
			"db-log",
			"sqitch-db",
			"migrations.log",
			50,
			"Show the database migration log",
			func(step nativeStep) error {
				return step.sqitch("log")
			},
		),
		newStep(
			"db-rebase",
			"sqitch-db",
			"migrations.rebase",
			50,
			"Revert and redeploy the database migrations",
			func(step nativeStep) error {
				return step.sqitch("rebase", step.sqitchEnvironment(step.args...)...)
			},
		),
		newStep(
			"db-revert",
			"sqitch-db",
			"migrations.revert",
			50,
			"Revert the database migrations",
			func(step nativeStep) error {
				return step.sqitch("revert", step.sqitchEnvironment(step.args...)...)
			},
		),
		newStep("init", "sqitch-db", "migrations.deploy", 50,
			"Deploy the database migrations, or rebase them with --clean",
			(nativeStep).initMigrations),
	}
}

// sqitchEnvironment adds the environment to the arguments of a deploy,
// revert or rebase, for the migration scripts.
func (step nativeStep) sqitchEnvironment(args ...string) []string {
	return slices.Concat(args, []string{"--set", "env='" + step.getenv("taito_env") + "'"})
}

// deployMigrations deploys the migrations, passing the arguments to sqitch
// deploy.
func (step nativeStep) deployMigrations() error {
	return step.deployDatabases(step.args)
}

// deployDatabases deploys the migrations of the target, or of every
// database, with the sqitch deploy arguments args.
func (step nativeStep) deployDatabases(args []string) error {
	for _, target := range targetDatabases(step.getenv) {
		db := step.forDatabase(target)
		db.println("Deploying changes to database " + db.getenv("database_name"))

		if err := db.sqitch("deploy", db.sqitchEnvironment(args...)...); err != nil {
			return err
		}
	}

	return nil
}

// initMigrations deploys the migrations of every database. With --clean it
// rebases them, and deploys them when the rebase fails.
func (step nativeStep) initMigrations() error {
	if !step.hasArg("--clean") {
		return step.deployDatabases(nil)
	}

	for _, target := range targetDatabases(step.getenv) {
		db := step.forDatabase(target)
		db.println("Rebasing database " + db.getenv("database_name"))
		err := db.sqitch("rebase", db.sqitchEnvironment()...)

		if err != nil && !process.IsInterrupted(step.ctx, err) {
			err = db.sqitch("deploy", db.sqitchEnvironment()...)
		}

		if err != nil {
			return err
		}
	}

	return nil
}

// sqitch runs a Sqitch operation in the directory of the database target.
// Remote environments use the manager user of the
// database.
func (step nativeStep) sqitch(operation string, args ...string) error {
	directory := cmp.Or(step.getenv("taito_target"), "database")

	if !fileExists(filepath.Join(directory, "sqitch.conf")) {
		step.println("SKIP: File './" + directory + "/sqitch.conf' does not exist.")
		return nil
	}

	engine := cmp.Or(step.getenv("database_type"), "pg")
	user := step.getenv("database_name") + "_app"

	if engine == "mysql" {
		user = "root"
	}

	credentials := database.Credentials{
		User:     cmp.Or(step.getenv("database_username"), user),
		Password: cmp.Or(step.getenv("database_password"), step.getenv("taito_default_password")),
	}

	if step.getenv("taito_env") != "local" {
		users := step.exposeDatabaseUsers()

		if build := users.getenv(
			"database_build_username",
		); users.getenv(
			"database_build_password",
		) != "" {
			credentials = database.Credentials{
				User:     build,
				Password: users.getenv("database_build_password"),
			}
		} else if build != "" {
			step.println("Password for " + build + ":")
			credentials = database.Credentials{User: build, Password: step.readHiddenLine()}
		}
	}

	connection := database.Connection{
		Name: step.getenv(
			"database_name",
		),
		Host:        step.getenv("database_host"),
		Port:        step.getenv("database_port"),
		Credentials: credentials,
	}

	switch {
	case engine == "pg":
		connection = step.secureDatabase(connection, false)
	case engine == "mysql" && operation != "add":
		connection = step.secureDatabase(connection, true)
	}

	migration := database.Migration{
		Directory: directory, Dialect: engine, Connection: connection,
		Runner: step.runner, Streams: step.interactiveStreams(),
	}

	return statusOf(migration.Run(step.ctx, operation, args))
}
