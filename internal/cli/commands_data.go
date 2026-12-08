package cli

import (
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/TaitoUnited/taito-go/internal/database"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/secret"
	"github.com/TaitoUnited/taito-go/internal/workload"
)

func (app *App) databaseCommand() *cobra.Command {
	var singleTransaction, yes bool

	confirmFlag := func(flags *pflag.FlagSet) {
		flags.BoolVar(&yes, "yes", false, "confirm the change without asking")
	}

	action := func(use, short string, args cobra.PositionalArgs, example string, flags ...func(*pflag.FlagSet)) *cobra.Command {
		return app.command(spec{
			use: use, short: short, args: args, example: example, plan: true, targets: databaseTargets,
			flags: func(set *pflag.FlagSet) {
				for _, add := range flags {
					add(set)
				}
			},
			runConfig: func(cmd *cobra.Command, args []string, config project.Effective) error {
				return app.runDatabase(cmd, config, args[0], args[1:], singleTransaction, yes)
			},
		})
	}

	return app.group("database", "Run commands against a configured database",
		described("Connect opens an interactive SQL client on a database: pgcli when it is installed, otherwise\n"+
			"psql, for PostgreSQL, and mysql for MySQL. It connects to the host and port of the database as its\n"+
			"user, with the password from passwordEnv or passwordSecret. For a remote database behind a proxy,\n"+
			"start 'taito database proxy' in another terminal first.",
			action("connect TARGET", "Open an interactive SQL client on a database", cobra.ExactArgs(1), examples(
				"# Connect to the local database",
				"taito database connect database",
				"# Connect to the dev database, with its proxy running in another terminal",
				"taito database connect --env dev database",
			))),
		described("Status lists the sessions of a PostgreSQL database: user, process ID, state, start time and\n"+
			"how long the current query has run. It changes nothing; to end the sessions, use\n"+
			"'taito database kill'.",
			action("status TARGET", "List the sessions of a PostgreSQL database", cobra.ExactArgs(1), examples(
				"taito database status --env dev database",
			))),
		described("Dump writes the contents of a database as SQL to FILE, with pg_dump for PostgreSQL and mysqldump\n"+
			"for MySQL. An existing FILE is replaced only when the dump succeeds. Load the dump with\n"+
			"'taito database import'.",
			action("dump TARGET FILE", "Write a database to an SQL file", cobra.ExactArgs(2), examples(
				"# Write the dev database as SQL to dev.sql",
				"taito database dump --env dev database dev.sql",
			))),
		described("Import runs the SQL statements of FILE in a database with psql or mysql, and stops at the first\n"+
			"statement that fails. The statements before it stay applied, unless --single-transaction rolls\n"+
			"them all back (PostgreSQL only). Outside the local environment, it asks for confirmation unless\n"+
			"--yes is given; without a terminal, --yes is required.",
			action("import TARGET FILE", "Run an SQL file in a database", cobra.ExactArgs(2), examples(
				"# Load a dump into the local database",
				"taito database import database dev.sql",
				"# Show the client command without running it",
				"taito database import --env dev --plan database dev.sql",
				"# Roll back every statement if one fails (PostgreSQL)",
				"taito database import --env dev --single-transaction database fix.sql",
			), func(flags *pflag.FlagSet) {
				flags.BoolVar(&singleTransaction, "single-transaction", false,
					"run the file in one transaction, so that an error leaves the database unchanged (PostgreSQL)")
			}, confirmFlag)),
		described("Restore restores an archive that 'pg_dump --format=custom' wrote into a PostgreSQL database, with\n"+
			"pg_restore. Outside the local environment, it asks for confirmation unless --yes is given; without\n"+
			"a terminal, --yes is required. For SQL dumps, use 'taito database import'.",
			action("restore TARGET FILE", "Restore a PostgreSQL archive into a database", cobra.ExactArgs(2), examples(
				"# Restore an archive made with pg_dump --format=custom",
				"taito database restore --env dev database backup.dump",
			), confirmFlag)),
		described("Create creates the database of a target on its PostgreSQL server with psql, connecting to the\n"+
			"maintenanceDatabase of the target as its user. "+confirmHelp,
			app.databaseLifecycleCommand("create TARGET", "Create a PostgreSQL database", examples(
				"taito database create --env dev database",
				"# Show the command without running it",
				"taito database create --env dev --plan database",
			))),
		described("Drop ends the sessions of a PostgreSQL database and drops the database with psql, connecting to\n"+
			"the maintenanceDatabase of the target. The data is lost. "+confirmHelp,
			app.databaseLifecycleCommand("drop TARGET", "Drop a PostgreSQL database", examples(
				"taito database drop --env dev database",
				"# Skip the confirmation, such as in scripts",
				"taito database drop --env dev --yes database",
			))),
		described("Recreate drops a database and creates it again empty: for PostgreSQL it first ends the sessions\n"+
			"of the database. The data is lost. Run the migrations again afterwards with\n"+
			"'taito database migrate deploy'. "+confirmHelp,
			app.databaseLifecycleCommand("recreate TARGET", "Replace a database with an empty one", examples(
				"# Start over with an empty local database",
				"taito database recreate database",
				"taito database recreate --env dev --yes database",
			))),
		described("Kill ends every session of a PostgreSQL database except its own, such as before a drop or after\n"+
			"a client has hung. "+confirmHelp,
			app.databaseLifecycleCommand("kill TARGET", "End the sessions of a PostgreSQL database", examples(
				"taito database kill --env dev database",
			))),
		app.migrateCommand(),
		app.databaseProxyCommand(),
	)
}

// changesDatabase lists the database actions that load a file, which are
// confirmed outside the local environment.
var changesDatabase = map[string]bool{"import": true, "restore": true}

func (app *App) runDatabase(cmd *cobra.Command, config project.Effective, alias string, rest []string, singleTransaction, yes bool) error {
	db, ok := config.Databases[alias]

	if !ok {
		return fmt.Errorf("configure database target %q in %s", alias, config.Path)
	}

	request, err := database.Parse(append([]string{db.Dialect, cmd.Name()}, rest...))

	if err != nil {
		return err
	}

	if singleTransaction && db.Dialect != "postgres" {
		return usageErrorf(cmd, "--single-transaction is for PostgreSQL; MySQL commits DDL statements implicitly")
	}

	request.SingleTransaction = singleTransaction

	if request.File != "" {
		request.File, err = filepath.Abs(request.File)

		if err != nil {
			return fmt.Errorf("resolve database file path: %w", err)
		}
	}

	if changesDatabase[cmd.Name()] && !yes && !app.plan && config.Environment != "" && config.Environment != "local" {
		address := net.JoinHostPort(db.Host, strconv.Itoa(db.TCPPort()))
		change := fmt.Sprintf("%s %s into database %q at %s (%s)", cmd.Name(), filepath.Base(request.File), db.Name, address, config.Environment)

		if err := app.confirmChange(cmd, change); err != nil {
			return err
		}
	}

	// A plan needs no password: it never prints one.
	connection, err := app.providers().DatabaseConnection(cmd.Context(), config, alias, !app.plan)

	if err != nil {
		return err
	}

	if app.plan {
		return app.execute(cmd.Context(), config, []process.Command{request.Command(connection)})
	}

	request.Runner, request.Streams = app.Runner, process.Terminal(app.Stdout)

	return request.Run(cmd.Context(), connection)
}

func (app *App) migrateCommand() *cobra.Command {
	action := func(use, short, example string) *cobra.Command {
		return app.command(spec{
			use: use, short: short, example: example, args: cobra.MinimumNArgs(1), passthrough: true, plan: true,
			targets: targetsWhere(func(config project.Effective) map[string]project.Database { return config.Databases },
				func(db project.Database) bool { return db.MigrationsDirectory != "" }),
			runConfig: func(cmd *cobra.Command, args []string, config project.Effective) error {
				return app.runMigration(cmd, config, args[0], args[1:])
			},
		})
	}

	return app.group("migrate", "Manage Sqitch migrations for a configured database",
		described("Add creates the deploy, revert and verify scripts of a new change in the migrationsDirectory of\n"+
			"a database, and adds the change to the Sqitch plan, with sqitch add. It does not connect to the\n"+
			"database.",
			action("add TARGET [SQITCH OPTION ...]", "Add a migration", examples(
				"# Add deploy, revert and verify scripts for a change called users",
				"taito database migrate add database users -n 'Add users table'",
			))),
		described("Deploy applies the changes of the Sqitch plan that the database does not have yet, with sqitch\n"+
			"deploy. Use --to to stop at a change.",
			action("deploy TARGET [SQITCH OPTION ...]", "Apply the pending migrations", examples(
				"taito database migrate deploy database",
				"# Put taito options before TARGET; the rest goes to sqitch",
				"taito database migrate deploy --env dev database --to users",
				"# Show the sqitch command without running it",
				"taito database migrate deploy --env dev --plan database",
			))),
		described("Revert reverts deployed changes with sqitch revert: all of them, or those after the change that\n"+
			"--to names. Sqitch asks for confirmation unless -y is given.",
			action("revert TARGET [SQITCH OPTION ...]", "Revert migrations", examples(
				"# Revert the latest change",
				"taito database migrate revert --env dev database --to @HEAD^ -y",
			))),
		described("Rebase reverts changes and deploys them again with sqitch rebase, such as after editing a change\n"+
			"that only your local database has.",
			action("rebase TARGET [SQITCH OPTION ...]", "Revert and redeploy migrations", examples(
				"# Revert and redeploy the latest change",
				"taito database migrate rebase database --onto @HEAD^ -y",
			))),
		described("Log prints the deployment history of a database with sqitch log. It changes nothing.",
			action("log TARGET [SQITCH OPTION ...]", "Show the migration history of a database", examples(
				"taito database migrate log --env dev database",
			))),
	)
}

func (app *App) runMigration(cmd *cobra.Command, config project.Effective, alias string, options []string) error {
	operation := cmd.Name()
	db, ok := config.Databases[alias]

	if !ok || db.MigrationsDirectory == "" {
		return fmt.Errorf("configure migrationsDirectory for database target %q in %s", alias, config.Path)
	}

	connection, err := app.providers().DatabaseConnection(cmd.Context(), config, alias, operation != "add" && !app.plan)

	if err != nil {
		return err
	}

	migration := database.Migration{
		Directory: filepath.Join(config.Directory, db.MigrationsDirectory),
		Dialect:   db.Dialect, Connection: connection, Runner: app.Runner, Streams: process.Terminal(app.Stdout),
	}

	if app.plan {
		step, err := migration.Command(operation, options)

		if err != nil {
			return err
		}

		return app.execute(cmd.Context(), config, []process.Command{step})
	}

	return migration.Run(cmd.Context(), operation, options)
}

func (app *App) databaseProxyCommand() *cobra.Command {
	return app.command(spec{
		use:   "proxy TARGET [PORT] [-- COMMAND [ARG ...]]",
		short: "Make a remote database reachable on a local port",
		long: "Proxy forwards a remote database to a port of 127.0.0.1 so that clients, GUI tools and scripts can\n" +
			"reach it: with the Cloud SQL Auth Proxy for a cloudSQL proxy, and with kubectl port-forward for a\n" +
			"kubernetes proxy. It runs in the foreground until Ctrl-C.\n\n" +
			"With a command after '--', the proxy runs until the command exits, and the command runs in the\n" +
			"current directory. A database with a local proxy, such as one that Docker Compose publishes, needs\n" +
			"no proxy: the command prints its connection details, or runs the command directly.\n\n" +
			"For a Kubernetes proxy, --plan prints the pod lookup and names the pod POD in the port-forward\n" +
			"command, because the proxy finds its pod when it runs.",
		example: examples(
			"# Forward the dev database to its configured port until Ctrl-C",
			"taito database proxy --env dev database",
			"# Use local port 6000 instead",
			"taito database proxy --env dev database 6000",
			"# Run a command while the proxy is up",
			"taito database proxy --env dev database -- npm run db:seed",
		),
		plan: true,
		json: true,
		args: func(cmd *cobra.Command, args []string) error {
			args, command, dashed := splitAtDash(cmd, args)

			if dashed && len(command) == 0 {
				return usageErrorf(cmd, "specify a command after --")
			}

			return cobra.RangeArgs(1, 2)(cmd, args)
		},
		targets: targetsWhere(func(config project.Effective) map[string]project.Database { return config.Databases },
			func(db project.Database) bool { return db.Proxy != nil }),
		runConfig: func(cmd *cobra.Command, args []string, config project.Effective) error {
			args, command, _ := splitAtDash(cmd, args)
			return app.runDatabaseProxy(cmd, config, args, command)
		},
	})
}

// splitAtDash splits args at the "--" that Cobra removed: the arguments
// before it and the command after it. dashed reports whether there was one.
func splitAtDash(cmd *cobra.Command, args []string) (before, after []string, dashed bool) {
	dash := cmd.ArgsLenAtDash()

	if dash < 0 {
		return args, nil, false
	}

	return args[:dash], args[dash:], true
}

// runDatabaseProxy publishes the database on a local port. With command,
// the proxy runs until command exits; command runs in the current
// directory for every kind of proxy.
func (app *App) runDatabaseProxy(cmd *cobra.Command, config project.Effective, args, command []string) error {
	db, ok := config.Databases[args[0]]

	if !ok || db.Proxy == nil {
		return fmt.Errorf("configure a proxy for database target %q in %s", args[0], config.Path)
	}

	port := strconv.Itoa(db.TCPPort())

	if local := db.Proxy.Local; local != nil && local.Port != 0 {
		port = strconv.Itoa(local.Port)
	}

	if len(args) == 2 {
		var err error

		if port, err = workload.ParseTCPPort(args[1]); err != nil {
			return asUsageError(cmd, err)
		}
	}

	var steps []process.Command

	if len(command) > 0 {
		steps = append(steps, process.New("", command...))
	}

	if db.Proxy.Local != nil {
		if len(steps) > 0 {
			return app.execute(cmd.Context(), config, steps)
		}

		endpoint := database.PublishedEndpoint(port, db.Name)

		return app.write(endpoint, endpoint.Write)
	}

	if app.plan && db.Proxy.Kubernetes != nil {
		proxy, err := app.providers().KubernetesProxyPlan(config, args[0], port)

		if err != nil {
			return err
		}

		return app.execute(cmd.Context(), config, append(proxy, steps...))
	}

	proxy, ready, err := app.providers().DatabaseProxy(cmd.Context(), config, args[0], port)

	if err != nil {
		return err
	}

	if app.plan {
		return app.execute(cmd.Context(), config, append([]process.Command{proxy}, steps...))
	}

	// The proxy expects the command after a "--" and runs it in the current
	// directory.
	var continuation []string

	if len(command) > 0 {
		continuation = append([]string{"--"}, command...)
	}

	run := database.Proxy{Command: proxy, Ready: ready, Runner: app.Runner, Streams: app.streams()}

	if app.verbose {
		run.Log = app.Stderr
	}

	return run.Run(cmd.Context(), continuation)
}

func (app *App) secretCommands() []*cobra.Command {
	var readFile, writeFile string
	var force bool

	return []*cobra.Command{
		app.command(spec{
			use: "read TARGET", short: "Print the value of a secret from its store",
			long: "Read reads a secret of taito.yaml from its store, the latest version in Google Secret Manager or a\n" +
				"key of a Kubernetes secret, and prints the value to stdout exactly as stored. --file writes it to a\n" +
				"file that only you can read instead. A binary value is not printed to a terminal unless --force\n" +
				"is given. --plan prints the provider command without reading the secret.",
			args: cobra.ExactArgs(1), targets: secretTargets, plan: true,
			example: examples(
				"taito secret read --env dev registry-token",
				"# Write the value to a new file that only you can read",
				"taito secret read --env dev --file tmp/service-account.json service-account",
				"# Show the provider command without reading the secret",
				"taito secret read --env dev --plan registry-token",
			),
			flags: func(flags *pflag.FlagSet) {
				flags.StringVar(&readFile, "file", "", "write the value to a file that only you can read, instead of stdout")
				flags.BoolVar(&force, "force", false, "write a binary value to a terminal")
			},
			run: func(cmd *cobra.Command, args []string) error {
				return app.readSecret(cmd, args[0], readFile, force)
			},
		}),
		app.command(spec{
			use: "write TARGET", short: "Store a new value of a secret",
			long: "Write reads a value from stdin, or from a file with --file, and stores it as a secret of taito.yaml:\n" +
				"as a new version in Google Secret Manager, or in the key of a Kubernetes secret. The secret must\n" +
				"exist already. The value is stored exactly as read, including a trailing newline, so pipe it with\n" +
				"printf rather than echo. Write does not ask for confirmation. --plan prints the provider command,\n" +
				"which gets the value on stdin, without reading the value or changing the secret.",
			args: cobra.ExactArgs(1), targets: secretTargets, plan: true,
			example: examples(
				"printf '%s' \"$TOKEN\" | taito secret write --env dev registry-token",
				"taito secret write --env dev --file service-account.json service-account",
			),
			flags: func(flags *pflag.FlagSet) {
				flags.StringVar(&writeFile, "file", "", "read the value from a file instead of stdin")
			},
			run: func(cmd *cobra.Command, args []string) error {
				return app.writeSecret(cmd, args[0], writeFile)
			},
		}),
	}
}

func (app *App) readSecret(cmd *cobra.Command, alias, destination string, force bool) error {
	if cmd.Flags().Changed("file") &&
		(destination == "" || filepath.Base(destination) == "." || strings.HasSuffix(destination, string(filepath.Separator))) {
		return usageErrorf(cmd, "invalid secret output path %q", destination)
	}

	config, err := app.resolve()

	if err != nil {
		return err
	}

	if app.plan {
		return app.planSecret(cmd, config, alias, false)
	}

	value, err := app.providers().ReadSecret(cmd.Context(), config, alias)

	if err != nil {
		return err
	}

	if destination == "" {
		if !force && process.IsTerminal(app.Stdout) && binary(value) {
			return fmt.Errorf("secret %q is binary; write it with --file=PATH, redirect stdout, or pass --force", alias)
		}

		_, err := app.Stdout.Write(value)

		return err
	}

	return secret.WriteFile(filepath.Dir(destination), filepath.Base(destination), func(file io.Writer) error {
		_, err := file.Write(value)
		return err
	})
}

// planSecret prints the provider command that reads or writes a secret.
func (app *App) planSecret(cmd *cobra.Command, config project.Effective, alias string, write bool) error {
	step, err := app.providers().SecretCommand(config, alias, write)

	if err != nil {
		return err
	}

	return app.execute(cmd.Context(), config, []process.Command{step})
}

func (app *App) writeSecret(cmd *cobra.Command, alias, source string) error {
	input := app.Stdin

	if cmd.Flags().Changed("file") {
		if source == "" {
			return usageErrorf(cmd, "specify a secret input path with --file=PATH")
		}

		file, err := os.Open(source)

		if err != nil {
			return fmt.Errorf("open secret input: %w", err)
		}

		defer file.Close()

		input = file
	}

	config, err := app.resolve()

	if err != nil {
		return err
	}

	// A plan does not wait for a value on stdin.
	if app.plan {
		return app.planSecret(cmd, config, alias, true)
	}

	data, err := io.ReadAll(input)

	if err != nil {
		return fmt.Errorf("read secret input: %w", err)
	}

	return app.providers().WriteSecret(cmd.Context(), config, alias, data)
}

// binary reports whether value would garble a terminal: it is not UTF-8 or
// holds control characters other than tabs and line breaks.
func binary(value []byte) bool {
	if !utf8.Valid(value) {
		return true
	}

	return strings.ContainsFunc(string(value), func(r rune) bool {
		return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t'
	})
}
