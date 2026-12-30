package cli

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/TaitoUnited/taito-go/internal/database"
	"github.com/TaitoUnited/taito-go/internal/ops"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/secret"
	"github.com/TaitoUnited/taito-go/internal/ui"
	"github.com/TaitoUnited/taito-go/internal/workload"
)

// databaseEnvHelp tells when the database commands need --env.
const databaseEnvHelp = "Without --env, the database commands run in local and refuse a database with a cloudSQL,\n" +
	"kubernetes or ssh proxy, or a password in a remote secret store: pass --env to reach it."

func (app *App) databaseCommand() *cobra.Command {
	var singleTransaction, yes bool
	var user string

	confirmFlag := func(flags *pflag.FlagSet) {
		flags.BoolVar(&yes, "yes", false, "confirm the change without asking")
	}

	action := func(use, short string, args cobra.PositionalArgs, example string, flags ...func(*pflag.FlagSet)) *cobra.Command {
		return app.command(spec{
			use:     use,
			short:   short,
			args:    args,
			example: example,
			plan:    true,
			targets: databaseTargets,
			flags: func(set *pflag.FlagSet) {
				for _, add := range flags {
					add(set)
				}
			},
			runConfig: func(cmd *cobra.Command, args []string, config project.Effective) error {
				// The client options of connect come after --, which Cobra
				// removed: Parse takes them after it.
				before, options, dashed := splitAtDash(cmd, args)

				if len(before) == 0 {
					return asUsageError(cmd, fmt.Errorf("name the database before --"))
				}

				rest := slices.Clone(before[1:])

				if dashed {
					rest = append(append(rest, "--"), options...)
				}

				return app.runDatabase(cmd, config, before[0], rest, databaseOptions{
					singleTransaction: singleTransaction, yes: yes, user: user,
				})
			},
		})
	}

	return app.group(
		"database",
		"Run commands against a configured database",
		described(
			"Connect opens an interactive SQL client on a database: pgcli when it is installed, otherwise\n"+
				"psql, for PostgreSQL, and mysql for MySQL. It connects to the host and port of the database as its\n"+
				"user, with the password from passwordEnv or passwordSecret. --user connects as another user: with\n"+
				"the password setting of the role in roles whose user it is, or otherwise without a password, which\n"+
				"the client asks for. Options after -- go to the client, such as -c for a statement of psql.\n\n"+
				"Like the other database commands, connect starts the cloudSQL, kubernetes or ssh proxy of the\n"+
				"database when its local port is closed, and stops the proxy afterwards. It starts none when the\n"+
				"port is open, such as with '"+rootName+" database proxy' running in another terminal, which saves the\n"+
				"start-up time of each command.\n\n"+databaseEnvHelp,
			action(
				"connect TARGET [-- CLIENT OPTION ...]",
				"Open an interactive SQL client on a database",
				databaseConnectArgs,
				examples(
					"# Connect to the local database",
					rootName+" database connect database",
					"# Connect to the dev database; its proxy starts and stops with the client",
					rootName+" database connect --env dev database",
					"# Connect as the viewer of roles, with its password setting",
					rootName+" database connect --env dev --user shop_viewer database",
					"# Run one statement with psql and exit",
					rootName+" database connect --env dev database -- -c 'SELECT count(*) FROM orders'",
				),
				func(flags *pflag.FlagSet) {
					flags.StringVar(&user, "user", "",
						"connect as this database user instead of the user of the database")
				},
			),
		),
		described(
			"Status lists the sessions of a database. For PostgreSQL it shows the user, process ID, state,\n"+
				"start time and how long the current query has run, from pg_stat_activity. For MySQL it shows the\n"+
				"ID, user, client host, command, state and seconds in that state, from the process list; a user\n"+
				"without the PROCESS privilege sees only its own sessions. It changes nothing; to end the\n"+
				"sessions, use '"+rootName+" database kill'.",
			action("status TARGET", "List the sessions of a database", cobra.ExactArgs(1), examples(
				rootName+" database status --env dev database",
			)),
		),
		described(
			"Dump writes the contents of a database as SQL to FILE, with pg_dump for PostgreSQL and mysqldump\n"+
				"for MySQL. An existing FILE is replaced only when the dump succeeds. Load the dump with\n"+
				"'"+rootName+" database import'. The options after -- go to pg_dump or mysqldump as they are.",
			action(
				"dump TARGET FILE [-- DUMP OPTION ...]",
				"Write a database to an SQL file",
				databaseDumpArgs,
				examples(
					"# Write the dev database as SQL to dev.sql",
					rootName+" database dump --env dev database dev.sql",
					"# Only the schema, with an option of pg_dump",
					rootName+" database dump --env dev database schema.sql -- --schema-only",
				),
			),
		),
		described(
			"Import runs the SQL statements of FILE in a database with psql or mysql, and stops at the first\n"+
				"statement that fails. The statements before it stay applied, unless --single-transaction rolls\n"+
				"them all back (PostgreSQL only). Outside the local environment, it asks for confirmation unless\n"+
				"--yes is given; without a terminal, --yes is required.",
			action(
				"import TARGET FILE",
				"Run an SQL file in a database",
				cobra.ExactArgs(2),
				examples(
					"# Load a dump into the local database",
					rootName+" database import database dev.sql",
					"# Show the client command without running it",
					rootName+" database import --env dev --plan database dev.sql",
					"# Roll back every statement if one fails (PostgreSQL)",
					rootName+" database import --env dev --single-transaction database fix.sql",
				),
				func(flags *pflag.FlagSet) {
					flags.BoolVar(
						&singleTransaction,
						"single-transaction",
						false,
						"run the file in one transaction, so that an error leaves the database unchanged (PostgreSQL)",
					)
				},
				confirmFlag,
			),
		),
		described(
			"Restore restores an archive that 'pg_dump --format=custom' wrote into a PostgreSQL database, with\n"+
				"pg_restore. Outside the local environment, it asks for confirmation unless --yes is given; without\n"+
				"a terminal, --yes is required. For SQL dumps, use '"+rootName+" database import'.",
			action(
				"restore TARGET FILE",
				"Restore a PostgreSQL archive into a database",
				cobra.ExactArgs(2),
				examples(
					"# Restore an archive made with pg_dump --format=custom",
					rootName+" database restore --env dev database backup.dump",
				),
				confirmFlag,
			),
		),
		described(
			"Create creates the database of a target on its server: with psql for PostgreSQL, connecting to\n"+
				"the maintenanceDatabase of the target, and with mysql for MySQL. For PostgreSQL it connects as the\n"+
				"user setting of the target, and without one as roles.manager.user, the owner of the database, like\n"+
				"drop, recreate and kill; the client asks for the password of a manager without a password setting.\n"+
				"For MySQL it connects as the user of the target.\n\n"+
				"The manager, app and viewer of roles that name a user get the privileges of their role: for\n"+
				"PostgreSQL the app may read and write, and the viewer read, what the user that creates the\n"+
				"database creates later, so run the migrations as that user. A user that is not on the server is\n"+
				"skipped with a note. --plan shows the SQL.\n\n"+
				"When roles.manager of the database has a passwordEnv or passwordSecret, create also manages the\n"+
				"users. It first creates the manager and the app and viewer that have a password setting, or gives\n"+
				"existing ones their passwords, as masterUser, or as the user of the target without one. For\n"+
				"PostgreSQL the manager then creates the database, which only the users may connect to. For MySQL\n"+
				"the same user as before creates the database and grants the privileges. Drop, recreate and kill\n"+
				"then connect as the manager for PostgreSQL, and as masterUser for MySQL, and read only the\n"+
				"password of that user. "+confirmHelp,
			app.databaseLifecycleCommand("create TARGET", "Create a database", examples(
				rootName+" database create --env dev database",
				"# Show the command without running it",
				rootName+" database create --env dev --plan database",
			)),
		),
		described(
			"Drop drops the database of a target: with psql for PostgreSQL, connecting to the\n"+
				"maintenanceDatabase of the target and ending the sessions of the database first, and with mysql\n"+
				"for MySQL. The data is lost. "+confirmHelp,
			app.databaseLifecycleCommand("drop TARGET", "Drop a database", examples(
				rootName+" database drop --env dev database",
				"# Skip the confirmation, such as in scripts",
				rootName+" database drop --env dev --yes database",
			)),
		),
		described(
			"Recreate drops a database and creates it again empty: for PostgreSQL it first ends the sessions\n"+
				"of the database. The users of roles get their privileges as with create. The data is lost. Run\n"+
				"the migrations again afterwards with '"+rootName+" database migrate deploy'. "+confirmHelp,
			app.databaseLifecycleCommand(
				"recreate TARGET",
				"Replace a database with an empty one",
				examples(
					"# Start over with an empty local database",
					rootName+" database recreate database",
					rootName+" database recreate --env dev --yes database",
				),
			),
		),
		described(
			"Kill ends every session of a database except its own, such as before a drop or after a client\n"+
				"has hung. For PostgreSQL it runs pg_terminate_backend for each session. MySQL has no statement for\n"+
				"the sessions of one database, so kill lists them from the process list and runs KILL CONNECTION\n"+
				"for each; ending the sessions of other users takes the CONNECTION_ADMIN privilege. "+confirmHelp,
			app.databaseLifecycleCommand("kill TARGET", "End the sessions of a database", examples(
				rootName+" database kill --env dev database",
			)),
		),
		described(
			"Users grants the users of roles their privileges on a database that exists, as create does, and on\n"+
				"its tables, sequences and functions. For a database with managed users, whose roles.manager has a\n"+
				"passwordEnv or passwordSecret, it first creates the users with a password setting, or gives\n"+
				"existing ones their passwords. Run it after rotating a password, or after adding a role.\n\n"+
				"--drop drops the managed users instead, as masterUser, or as the user of the target without\n"+
				"one: run it after '"+rootName+" database drop', when no other database uses the users. PostgreSQL\n"+
				"refuses to drop a user that still owns objects or has privileges in another database. Users that\n"+
				"a role no longer names are not Taito's to find: drop them with the SQL client. "+confirmHelp,
			app.databaseLifecycleCommand(
				"users TARGET",
				"Create or update the users of a database and their privileges",
				examples(
					"# Give the users the passwords of their secrets after a rotation",
					rootName+" database users --env dev database",
					"# Show the commands without running them",
					rootName+" database users --env dev --plan database",
					"# Drop the users of a database that is dropped",
					rootName+" database users --env pr-12 --drop database",
				),
			),
		),
		app.migrateCommand(),
		app.databaseProxyCommand(),
	)
}

// changesDatabase lists the database actions that load a file, which are
// confirmed outside the local environment.
var changesDatabase = map[string]bool{"import": true, "restore": true}

// databaseConnectArgs accepts the target of connect, and client options
// after --.
func databaseConnectArgs(cmd *cobra.Command, args []string) error {
	args, _, _ = splitAtDash(cmd, args)

	return cobra.ExactArgs(1)(cmd, args)
}

// databaseDumpArgs accepts the target and the file of dump, and options
// of the dump program after --.
func databaseDumpArgs(cmd *cobra.Command, args []string) error {
	args, _, _ = splitAtDash(cmd, args)

	return cobra.ExactArgs(2)(cmd, args)
}

// databaseOptions are the options of the database commands.
type databaseOptions struct {
	singleTransaction, yes bool
	// user is the user that connect connects as.
	user string
}

func (app *App) runDatabase(
	cmd *cobra.Command,
	config project.Effective,
	alias string,
	rest []string,
	options databaseOptions,
) error {
	singleTransaction, yes := options.singleTransaction, options.yes

	db, ok := config.Databases[alias]

	if !ok {
		return fmt.Errorf("configure database target %q in %s", alias, config.Path)
	}

	request, err := database.Parse(append([]string{db.Dialect, cmd.Name()}, rest...))

	if err != nil {
		return err
	}

	if singleTransaction && db.Dialect != "postgres" {
		return usageErrorf(
			cmd,
			"--single-transaction is for PostgreSQL; MySQL commits DDL statements implicitly",
		)
	}

	request.SingleTransaction = singleTransaction

	if request.File != "" {
		request.File, err = filepath.Abs(request.File)

		if err != nil {
			return fmt.Errorf("resolve database file path: %w", err)
		}
	}

	if changesDatabase[cmd.Name()] && !yes && !app.plan &&
		config.Environment != project.LocalEnvironment {
		host, port := db.ClientEndpoint()
		address := net.JoinHostPort(host, strconv.Itoa(port))
		change := fmt.Sprintf(
			"%s %s into database %q at %s (%s)",
			cmd.Name(),
			filepath.Base(request.File),
			db.Name,
			address,
			config.Environment,
		)

		if err := app.confirmChange(cmd, change); err != nil {
			return err
		}
	}

	if options.user != "" && !validDatabaseUser(options.user) {
		return usageErrorf(cmd, "invalid database user %q", options.user)
	}

	// A plan needs no password: it never prints one.
	connection, err := app.providers().
		DatabaseConnectionAs(cmd.Context(), config, alias, options.user, !app.plan)

	if err != nil {
		return err
	}

	if app.plan {
		return app.planDatabase(config, alias, []process.Command{request.Command(connection)})
	}

	request.Runner, request.Streams = app.Runner, app.terminalStreams()

	ctx := cmd.Context()

	// An import and a restore replace data, as a drop does.
	if changesDatabase[cmd.Name()] {
		ctx = destructive(ctx)
	}

	return app.throughProxy(ctx, config, alias, func(ctx context.Context) error {
		return request.Run(ctx, connection)
	})
}

// validDatabaseUser reports whether user may be passed to a database
// client as a user name: it is text without control characters and does
// not start with "-", which the client would read as an option.
func validDatabaseUser(user string) bool {
	return utf8.ValidString(user) && !strings.HasPrefix(user, "-") &&
		!strings.ContainsFunc(user, unicode.IsControl)
}

// listening reports whether something accepts connections at address.
var listening = func(address string) bool {
	connection, err := net.DialTimeout("tcp", address, 500*time.Millisecond)

	if err != nil {
		return false
	}

	_ = connection.Close()

	return true
}

// proxyPortWait bounds the wait for the port of a proxy that has reported
// that it is ready: a container runtime may open it a moment later.
var proxyPortWait = 10 * time.Second

// ownProxyOnly marks, in a context, a command that destroys data: it runs
// through a proxy that this run starts, and not through whatever listens
// on the port already, which may be the proxy of another environment that
// was left running.
type ownProxyOnly struct{}

// destructive returns ctx for a command that drops a database or its
// users, or replaces its data.
func destructive(ctx context.Context) context.Context {
	return context.WithValue(ctx, ownProxyOnly{}, true)
}

// throughProxy runs a database command with the proxy of the database
// forwarding it, and stops the proxy afterwards. It starts no proxy when
// the database has none or a local one, when the host that the commands
// connect to is not this computer, or when its port already accepts
// connections, such as with 'taito database proxy' running. planDatabase
// tells the same in a plan.
func (app *App) throughProxy(
	ctx context.Context,
	config project.Effective,
	alias string,
	run func(context.Context) error,
) error {
	db := config.Databases[alias]
	host, published := db.ClientEndpoint()
	port := strconv.Itoa(published)
	address := net.JoinHostPort(host, port)

	if db.RemoteProxy() == "" || !onThisComputer(host) ||
		os.Getenv(database.ProxyActive) == "true" {
		return run(ctx)
	}

	// The proxy that an enclosing call of this run started serves this
	// one too, as in environment apply, which checks, creates and fills a
	// database through one proxy.
	if own, _ := ctx.Value(ownProxy{}).(string); own == address {
		return run(ctx)
	}

	// An open port is taken as the proxy of the database, as that of
	// 'database proxy' in another terminal is. Taito cannot tell where it
	// leads, so it says that it did not start it: a proxy of another
	// environment that was left running on the same port leads there.
	if listening(address) {
		// What drops or replaces data does not go where Taito cannot tell.
		if strict, _ := ctx.Value(ownProxyOnly{}).(bool); strict {
			return fmt.Errorf(
				"port %s is open already, and Taito did not open it: what listens there may be "+
					"the proxy of another environment, and this command drops or replaces data of "+
					"database %q of %s. "+
					"Stop it and run the command again; Taito starts the proxy itself",
				address, db.Name, config.Environment,
			)
		}

		if err := ui.Write(app.Stderr, ui.Status{Tone: ui.Warn, Text: fmt.Sprintf(
			"Port %s is open already: using what listens there as the proxy of database %q (%s). "+
				"Stop it first if it is the proxy of another environment.",
			address, alias, config.Environment,
		)}); err != nil {
			return err
		}

		return run(ctx)
	}

	command, ready, err := app.providers().DatabaseProxy(ctx, config, alias, port)

	if err != nil {
		return err
	}

	starting := fmt.Sprintf("Starting the proxy of database %q on %s.\n", alias, address)

	if tunnel := db.Proxy.SSH; tunnel != nil {
		starting = fmt.Sprintf(
			"Opening an SSH tunnel to database %q through %s on %s.\n",
			alias,
			tunnel.Server,
			address,
		)
	}

	if _, err := io.WriteString(app.Stderr, starting); err != nil {
		return err
	}

	proxy := database.Proxy{Command: command, Ready: ready, Runner: app.Runner, Address: address,
		Listening: func() bool { return listening(address) }}

	if app.verbose {
		proxy.Log = app.Stderr
	}

	return proxy.Around(ctx, func(ctx context.Context) error {
		if err := waitForPort(ctx, address); err != nil {
			return err
		}

		return run(context.WithValue(ctx, ownProxy{}, address))
	})
}

// ownProxy is the key of the address of the proxy that throughProxy
// started, in the context of what runs through it.
type ownProxy struct{}

// onThisComputer reports whether host is this computer, where the proxy
// of a database listens.
func onThisComputer(host string) bool {
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback()
	}

	return host == "localhost"
}

// planDatabase prints the plan of a database command that connects to the
// database with the given alias through throughProxy. Its steps do not
// show the proxy, so the plan tells whether the command starts it.
func (app *App) planDatabase(
	config project.Effective,
	alias string,
	steps []process.Command,
) error {
	plan := newProcessPlan(config, app.planToolsImage(steps), steps)
	plan.Proxy = proxyPlan(config.Databases[alias])

	return app.writePlan(plan)
}

// proxyPlan tells whether the database commands start the cloudSQL,
// kubernetes or ssh proxy of db, and where it listens, as throughProxy
// decides. It is empty for a database without one.
func proxyPlan(db project.Database) string {
	kind := db.RemoteProxy()
	host, port := db.ClientEndpoint()

	switch {
	case kind == "":
		return ""
	case !onThisComputer(host):
		return fmt.Sprintf("none: host %s is not this computer, so %s does not start", host, kind)
	case os.Getenv(database.ProxyActive) == "true":
		return "none: a proxy of Taito forwards the database already"
	}

	address := net.JoinHostPort(host, strconv.Itoa(port))

	if cloud := db.Proxy.CloudSQL; cloud != nil {
		return fmt.Sprintf(
			"Cloud SQL proxy of %s:%s:%s on %s, started unless the port is open",
			cloud.Project,
			cloud.Region,
			cloud.Instance,
			address,
		)
	}

	if tunnel := db.Proxy.SSH; tunnel != nil {
		return fmt.Sprintf("SSH tunnel through %s to %s on %s, started unless the port is open",
			tunnel.Server, net.JoinHostPort(db.Host, strconv.Itoa(db.TCPPort())), address)
	}

	target := db.Proxy.Kubernetes.Target

	if namespace := db.Proxy.Kubernetes.Namespace; namespace != "" {
		target += " in namespace " + namespace
	}

	return fmt.Sprintf(
		"Kubernetes proxy of target %s port %d on %s, started unless the port is open",
		target,
		db.Proxy.Kubernetes.Port,
		address,
	)
}

// waitForPort waits up to proxyPortWait for address to accept connections,
// after the proxy that forwards it has reported that it is ready. It does
// not fail when the time is up: the command that follows tells why.
func waitForPort(ctx context.Context, address string) error {
	for deadline := time.Now().Add(proxyPortWait); !listening(address) && time.Now().Before(deadline); {
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-time.After(100 * time.Millisecond):
		}
	}

	return nil
}

func (app *App) migrateCommand() *cobra.Command {
	action := func(use, short, example string) *cobra.Command {
		var yes bool

		// Revert and rebase remove changes, so they ask first when a task
		// runs them in a remote environment. Sqitch asks by itself.
		name, _, _ := strings.Cut(use, " ")
		removes := name == "revert" || name == "rebase"

		migrate := app.command(spec{
			use:         use,
			short:       short,
			example:     example,
			args:        cobra.MinimumNArgs(1),
			passthrough: true,
			plan:        true,
			flags: func(flags *pflag.FlagSet) {
				usage := "answer yes to the confirm question of the task of migrate." + name

				if removes {
					usage = "run the task of migrate." + name + " in a remote environment without " +
						"asking, and answer yes to its confirm question"
				}

				flags.BoolVar(&yes, "yes", false, usage)
			},
			targets: targetsWhere(
				func(config project.Effective) map[string]project.Database { return config.Databases },
				func(db project.Database) bool {
					return db.MigrationsDirectory != "" || len(db.Migrate) > 0
				},
			),
			runConfig: func(cmd *cobra.Command, args []string, config project.Effective) error {
				return app.runMigration(cmd, config, args[0], args[1:], !removes || yes, yes)
			},
		})
		execute := migrate.RunE

		migrate.RunE = func(cmd *cobra.Command, args []string) error {
			if asksMigrateHelp(cmd, args) {
				return cmd.Help()
			}

			return execute(cmd, args)
		}

		return migrate
	}

	return described(
		"Migrate runs the migrations of a database with Sqitch, in the migrationsDirectory of the database,\n"+
			"or with the migration tool of the project. For a project that migrates with another tool, such\n"+
			"as Drizzle, Prisma, Flyway or golang-migrate, the migrate setting of the database names a task for\n"+
			"each command that the tool has, as in 'migrate: {deploy: db-migrate, status: db-status}'. A command\n"+
			"with a task runs the task instead of Sqitch, and gives it the arguments after TARGET as\n"+
			"'"+rootName+" task run' does: at the end of its command, or where the command says with \"$@\". A\n"+
			"task that has no place for them fails before anything runs.\n\n"+
			"With -h or --help as the only argument after TARGET, the command prints its help and runs\n"+
			"nothing. To give -h to the task or to Sqitch, put -- before TARGET.\n\n"+
			"Migrations connect as the manager, the owner of the database, when roles.manager names a user\n"+
			"with a password setting, and otherwise as the user of the other database commands.\n\n"+
			"The task gets the connection settings of the database in its environment:\n"+
			"TAITO_DATABASE_DIALECT, TAITO_DATABASE_HOST, TAITO_DATABASE_PORT, TAITO_DATABASE_NAME and\n"+
			"TAITO_DATABASE_USER, and when that user has a passwordEnv or passwordSecret also\n"+
			"TAITO_DATABASE_PASSWORD and TAITO_DATABASE_URL, a connection URL such as\n"+
			"postgres://USER:PASSWORD@HOST:PORT/NAME. The password is never an argument, and plans and traces\n"+
			"do not show it. Like the other database commands, migrate starts the cloudSQL, kubernetes or ssh\n"+
			"proxy of the database for the time the task runs, and the host and port are those of the proxy.\n"+
			"A task that runs in a Compose service gets the host and port of a database with a local proxy\n"+
			"as the containers reach it, its host and port settings. The exit status is that of the task.",
		app.group(
			"migrate",
			"Run the migrations of a configured database",
			described(
				"Add creates the deploy, revert and verify scripts of a new change in the migrationsDirectory of\n"+
					"a database, and adds the change to the Sqitch plan, with sqitch add, or runs the task of\n"+
					"migrate.add. It does not connect to the database.",
				action("add TARGET [ARG ...]", "Add a migration", examples(
					"# Add deploy, revert and verify scripts for a change called users",
					rootName+" database migrate add database users -n 'Add users table'",
				)),
			),
			described(
				"Deploy applies the changes that the database does not have yet: with sqitch deploy those of the\n"+
					"Sqitch plan, where --to stops at a change, or with the task of migrate.deploy.",
				action("deploy TARGET [ARG ...]", "Apply the pending migrations", examples(
					rootName+" database migrate deploy database",
					"# Put "+rootName+" options before TARGET; the rest goes to sqitch or the task",
					rootName+" database migrate deploy --env dev database --to users",
					"# Show the command without running it",
					rootName+" database migrate deploy --env dev --plan database",
				)),
			),
			described(
				"Revert reverts deployed changes with sqitch revert: all of them, or those after the change that\n"+
					"--to names. Sqitch asks for confirmation unless -y is given. With a task of migrate.revert, it\n"+
					"runs the task.",
				action("revert TARGET [ARG ...]", "Revert migrations", examples(
					"# Revert the latest change",
					rootName+" database migrate revert --env dev database --to @HEAD^ -y",
				)),
			),
			described(
				"Rebase reverts changes and deploys them again with sqitch rebase, such as after editing a change\n"+
					"that only your local database has, or runs the task of migrate.rebase.",
				action("rebase TARGET [ARG ...]", "Revert and redeploy migrations", examples(
					"# Revert and redeploy the latest change",
					rootName+" database migrate rebase database --onto @HEAD^ -y",
				)),
			),
			described(
				"Log prints the deployment history of a database with sqitch log, or runs the task of\n"+
					"migrate.log. It changes nothing.",
				action(
					"log TARGET [ARG ...]",
					"Show the migration history of a database",
					examples(
						rootName+" database migrate log --env dev database",
					),
				),
			),
			described(
				"Status tells which changes the database has and which are pending, with sqitch status, or runs\n"+
					"the task of migrate.status. It changes nothing.",
				action(
					"status TARGET [ARG ...]",
					"Show the deployed and the pending migrations",
					examples(
						rootName+" database migrate status --env dev database",
					),
				),
			),
			described(
				"Verify checks that the deployed changes are in place, with the verify scripts of sqitch verify,\n"+
					"or runs the task of migrate.verify. It changes nothing.",
				action(
					"verify TARGET [ARG ...]",
					"Check the deployed migrations",
					examples(
						rootName+" database migrate verify --env dev database",
					),
				),
			),
		),
	)
}

func (app *App) runMigration(
	cmd *cobra.Command,
	config project.Effective,
	alias string,
	options []string,
	confirmed, yes bool,
) error {
	operation := cmd.Name()
	db, ok := config.Databases[alias]

	if !ok {
		return fmt.Errorf("configure database target %q in %s", alias, config.Path)
	}

	if task := db.Migrate[operation]; task != "" {
		if !confirmed && !app.plan && config.Environment != project.LocalEnvironment {
			if err := app.confirmChange(cmd, fmt.Sprintf(
				"Run task %q, the %s of the migrations of database %q (%s)",
				task, operation, db.Name, config.Environment,
			)); err != nil {
				return err
			}
		}

		return app.runMigrationTask(cmd, config, alias, task, options, yes)
	}

	if db.MigrationsDirectory == "" {
		return fmt.Errorf(
			"configure migrate.%s, the task that runs the command, or migrationsDirectory, for Sqitch, "+
				"for database target %q in %s",
			operation,
			alias,
			config.Path,
		)
	}

	// Add writes files only, and connects to no database.
	var connection database.Connection

	if operation != "add" {
		var err error

		if connection, err = app.migrationConnection(cmd.Context(), config, alias); err != nil {
			return err
		}
	}

	migration := database.Migration{
		Directory:  filepath.Join(config.Directory, db.MigrationsDirectory),
		Dialect:    db.Dialect,
		Connection: connection,
		Runner:     app.Runner,
		Streams:    app.terminalStreams(),
	}

	if app.plan {
		step, err := migration.Command(operation, options)

		if err != nil {
			return err
		}

		if operation == "add" {
			return app.execute(cmd.Context(), config, []process.Command{step})
		}

		return app.planDatabase(config, alias, []process.Command{step})
	}

	if operation == "add" {
		return migration.Run(cmd.Context(), operation, options)
	}

	return app.throughProxy(cmd.Context(), config, alias, func(ctx context.Context) error {
		return migration.Run(ctx, operation, options)
	})
}

// migrationConnection returns the connection of the migrations of a
// database: as the manager, the owner of the database, when roles.manager
// names a user with a password setting, and otherwise as the user of the
// other database commands. A plan needs no password: it never prints one.
func (app *App) migrationConnection(
	ctx context.Context,
	config project.Effective,
	alias string,
) (database.Connection, error) {
	manager := config.Databases[alias].Roles.Manager
	user := ""

	if env, secret := manager.Password(); manager.User != "" && (env != "" || secret != "") {
		user = manager.User
	}

	return app.providers().DatabaseConnectionAs(ctx, config, alias, user, !app.plan)
}

// runMigrationTask runs the task that migrate names for a command of
// database migrate, with the connection settings of the database in its
// environment and the proxy of the database running.
func (app *App) runMigrationTask(
	cmd *cobra.Command,
	config project.Effective,
	alias, task string,
	options []string,
	yes bool,
) error {
	plan, err := app.taskFor(config, append([]string{task}, options...))

	if err != nil {
		return fmt.Errorf("migrate.%s of database target %q: %w", cmd.Name(), alias, err)
	}

	plan.confirm = app.taskConfirmation(cmd, yes)

	// Add writes files only, and connects to no database.
	if cmd.Name() == "add" {
		if app.plan {
			return app.writeTaskPlan(plan)
		}

		return app.runTask(cmd.Context(), plan)
	}

	connection, err := app.migrationConnection(cmd.Context(), config, alias)

	if err != nil {
		return err
	}

	db := config.Databases[alias]
	plan.variables, plan.secrets, plan.secretNames = databaseVariables(
		db,
		connection,
		plan.compose != nil,
	)

	if app.plan {
		plan.proxy = proxyPlan(db)

		return app.writeTaskPlan(plan)
	}

	return app.throughProxy(cmd.Context(), config, alias, func(ctx context.Context) error {
		return app.runTask(ctx, plan)
	})
}

// The variables that tell a task the connection settings of a database.
const (
	databaseDialectVariable  = "TAITO_DATABASE_DIALECT"
	databaseHostVariable     = "TAITO_DATABASE_HOST"
	databasePortVariable     = "TAITO_DATABASE_PORT"
	databaseNameVariable     = "TAITO_DATABASE_NAME"
	databaseUserVariable     = "TAITO_DATABASE_USER"
	databasePasswordVariable = "TAITO_DATABASE_PASSWORD" //nolint:gosec // the name of a variable
	databaseURLVariable      = "TAITO_DATABASE_URL"
)

// databaseVariables returns what a task gets to connect to db as
// connection: the settings as NAME=VALUE entries, with the TLS settings
// of the PostgreSQL client, and the password and the connection URL as
// secrets, which are never printed. names are the names of the secrets,
// for a plan, which has no password. A task in a Compose service reaches a
// database with a local proxy at its host and port settings, inside the
// network of the containers, rather than at the published port.
func databaseVariables(
	db project.Database,
	connection database.Connection,
	service bool,
) (variables, secrets, names []string) {
	host, port := connection.Host, connection.Port

	if service && db.Proxy != nil && db.Proxy.Local != nil {
		host, port = db.Host, strconv.Itoa(db.TCPPort())
	}

	variables = []string{
		databaseDialectVariable + "=" + db.Dialect,
		databaseHostVariable + "=" + host,
		databasePortVariable + "=" + port,
		databaseNameVariable + "=" + connection.Name,
		databaseUserVariable + "=" + connection.User,
	}
	variables = append(variables, connection.Environment...)

	if !connection.PasswordConfigured {
		return variables, nil, nil
	}

	address := url.URL{
		Scheme: db.Dialect,
		User:   url.UserPassword(connection.User, connection.Password),
		Host:   net.JoinHostPort(host, port),
		Path:   "/" + connection.Name,
	}

	return variables,
		[]string{
			databasePasswordVariable + "=" + connection.Password,
			databaseURLVariable + "=" + address.String(),
		},
		[]string{databasePasswordVariable, databaseURLVariable}
}

func (app *App) databaseProxyCommand() *cobra.Command {
	return app.command(spec{
		use:   "proxy TARGET [PORT] [-- COMMAND [ARG ...]]",
		short: "Make a remote database reachable on a local port",
		long: "Proxy forwards a remote database to a port of 127.0.0.1 so that clients, GUI tools and scripts can\n" +
			"reach it: with the Cloud SQL Auth Proxy for a cloudSQL proxy, with kubectl port-forward for a\n" +
			"kubernetes proxy, and with an SSH tunnel (ssh -L) for an ssh proxy. It runs in the foreground until\n" +
			"Ctrl-C. The " + rootName + " database commands start the proxy themselves when it is not running, so use this\n" +
			"command for other clients, or to keep one proxy open for many commands.\n\n" +
			"An SSH tunnel prints the connection details once its port accepts connections. ssh runs on this\n" +
			"computer with your keys, agent and SSH config, also in container mode, and never asks for a\n" +
			"passphrase or to accept a host key: load the key into ssh-agent, and connect once with ssh to\n" +
			"accept the key of a new server.\n\n" +
			"With a command after '--', the proxy runs until the command exits, and the command runs in the\n" +
			"current directory. A database with a local proxy, such as one that Docker Compose publishes, needs\n" +
			"no proxy: the command prints its connection details, or runs the command directly.\n\n" +
			"For a Kubernetes proxy, --plan prints the pod lookup and names the pod POD in the port-forward\n" +
			"command, because the proxy finds its pod when it runs.\n\n" + databaseEnvHelp,
		example: examples(
			"# Forward the dev database to its configured port until Ctrl-C",
			rootName+" database proxy --env dev database",
			"# Use local port 6000 instead",
			rootName+" database proxy --env dev database 6000",
			"# Run a command while the proxy is up",
			rootName+" database proxy --env dev database -- npm run db:seed",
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
		targets: targetsWhere(
			func(config project.Effective) map[string]project.Database { return config.Databases },
			func(db project.Database) bool { return db.Proxy != nil },
		),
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

// databaseEndpoint is the JSON form of 'taito database proxy' for a
// database with a local proxy: where clients connect to it.
type databaseEndpoint struct {
	SchemaVersion int    `json:"schemaVersion"`
	ConfigPath    string `json:"configPath"`
	Environment   string `json:"environment,omitempty"`
	Host          string `json:"host"`
	Port          int    `json:"port"`
	Database      string `json:"database"`
}

// runDatabaseProxy publishes the database on a local port. With command,
// the proxy runs until command exits; command runs in the current
// directory for every kind of proxy.
func (app *App) runDatabaseProxy(
	cmd *cobra.Command,
	config project.Effective,
	args, command []string,
) error {
	db, ok := config.Databases[args[0]]

	if !ok || db.Proxy == nil {
		return fmt.Errorf("configure a proxy for database target %q in %s", args[0], config.Path)
	}

	// A local proxy publishes the database at its client endpoint; the
	// other proxies forward it to the port of the database by default.
	_, published := db.ClientEndpoint()
	port := strconv.Itoa(published)

	if len(args) == 2 {
		var err error

		// Nothing forwards a port to a database with a local proxy.
		if db.Proxy.Local != nil {
			return usageErrorf(
				cmd,
				"database target %q has a local proxy, which forwards no port; omit PORT",
				args[0],
			)
		}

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

		endpoint := databaseEndpoint{
			SchemaVersion: 1, ConfigPath: config.Path, Environment: config.Environment,
			Host: project.LocalAddress, Port: published, Database: db.Name,
		}

		return app.write(endpoint, database.PublishedEndpoint(port, db.Name).Write)
	}

	// A running proxy prints the proxy's own output, not JSON.
	if app.jsonOutput() && !app.plan {
		return usageErrorf(cmd, "--output json needs --plan, or a database with a local proxy")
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

	address := net.JoinHostPort(database.LoopbackAddress, port)
	run := database.Proxy{
		Command:   proxy,
		Ready:     ready,
		Runner:    app.Runner,
		Streams:   app.streams(),
		Address:   address,
		Listening: func() bool { return listening(address) },
	}

	if app.verbose {
		run.Log = app.Stderr
	}

	if len(command) == 0 && db.Proxy.SSH != nil {
		return app.holdTunnel(cmd.Context(), run, db, port)
	}

	if len(command) == 0 {
		return run.Run(cmd.Context(), nil)
	}

	// The command runs in the current directory once the port accepts
	// connections, as with the proxy that the database commands start: a
	// proxy may report that it is ready a moment before its port opens.
	step := process.New("", command...)
	step.Environment = []string{database.ProxyActive + "=true"}

	return run.Around(cmd.Context(), func(ctx context.Context) error {
		if err := waitForPort(ctx, address); err != nil {
			return err
		}

		return process.Use(app.Runner).Run(ctx, step, run.Streams)
	})
}

// holdTunnel opens the SSH tunnel of db in the background, which prints
// nothing when it works, prints the connection details once its port
// accepts connections, and holds it open until Ctrl-C.
func (app *App) holdTunnel(
	ctx context.Context,
	tunnel database.Proxy,
	db project.Database,
	port string,
) error {
	opening := fmt.Sprintf(
		"Opening an SSH tunnel through %s to %s.",
		db.Proxy.SSH.Server,
		net.JoinHostPort(db.Host, strconv.Itoa(db.TCPPort())),
	)

	if err := ui.Write(app.Stderr, ui.Text(opening)); err != nil {
		return err
	}

	return tunnel.Around(ctx, func(ctx context.Context) error {
		details := &ui.Fields{}
		details.Add("Host", database.LoopbackAddress)
		details.Add("Port", port)
		details.Add("Database", db.Name)
		details.Add("User", db.ConnectionUser())

		status := ui.Status{
			Tone: ui.Good,
			Text: "The SSH tunnel is open. Connect with these details; press Ctrl-C to close it.",
		}

		if err := ui.Write(app.Stdout, status, details); err != nil {
			return err
		}

		<-ctx.Done()

		return context.Cause(ctx)
	})
}

// secretEnvHelp tells when the secret commands need --env.
const secretEnvHelp = "Without --env, the command runs in local and refuses a secret in a remote store, such as Google\n" +
	"Secret Manager or Kubernetes: pass --env, or --env local for a local cluster."

// secretNameHelp tells how the secret commands read a name.
const secretNameHelp = "A name may leave out what follows its last dot when one secret matches: 'api-key' is short for\n" +
	"'api-key.secret'.\n\n"

func (app *App) secretCommands() []*cobra.Command {
	var readFile, writeFile, writeFrom string
	var force, create bool
	var generating generateOptions
	var deleting deleteOptions

	return []*cobra.Command{
		app.command(spec{
			use:   "read TARGET",
			short: "Print the value of a secret from its store",
			long: "Read prints the value of a secret to stdout, exactly as stored.\n\n" +
				"  - --file writes the value to a file that only you can read instead.\n" +
				"  - A binary value is not printed to a terminal unless --force is given.\n" +
				"  - --plan prints the provider command, or the file, without reading the secret.\n\n" +
				secretNameHelp + secretEnvHelp,
			args:    cobra.ExactArgs(1),
			targets: secretTargets,
			plan:    true,
			example: examples(
				rootName+" secret read --env dev registry-token",
				"# Write the value to a new file that only you can read",
				rootName+" secret read --env dev --file tmp/service-account.json service-account",
				"# Show the provider command without reading the secret",
				rootName+" secret read --env dev --plan registry-token",
			),
			flags: func(flags *pflag.FlagSet) {
				flags.StringVar(&readFile, "file", "",
					"write the value to a file that only you can read, instead of stdout")
				flags.BoolVar(&force, "force", false, "write a binary value to a terminal")
			},
			run: func(cmd *cobra.Command, args []string) error {
				return app.readSecret(cmd, args[0], readFile, force)
			},
		}),
		app.command(spec{
			use:   "write TARGET",
			short: "Store a new value of a secret",
			long: "Write stores a value that you have. It reads the value from stdin, or from a file with --file.\n" +
				"In a terminal, without either, you type it twice, without echo. To store a random value, use\n" +
				"'" + rootName + " secret generate'.\n\n" +
				"The secret must exist in its store, unless --create is given. It creates:\n\n" +
				"  - a Google Secret Manager secret, with automatic replication\n" +
				"  - a Kubernetes secret, in its namespace, which must exist\n" +
				"  - a file with mode 0600, in a directory that Taito creates with mode 0700\n\n" +
				"A value from stdin or a file is stored exactly as read, including a trailing newline, so pipe it\n" +
				"with printf rather than echo. A typed value has no newline: use --file or a pipe for a value of\n" +
				"several lines or of more than 1000 characters.\n\n" +
				"  - --from-env copies the value that the secret has in another environment.\n" +
				"  - Write does not ask for confirmation.\n" +
				"  - --plan prints the provider command, without reading the value or changing the secret.\n\n" +
				secretNameHelp + secretEnvHelp,
			args:    cobra.ExactArgs(1),
			targets: secretTargets,
			plan:    true,
			example: examples(
				"# Type the value in a terminal, without echo",
				rootName+" secret write --env dev registry-token",
				"# Pipe the value in",
				"printf '%s' \"$TOKEN\" | "+rootName+" secret write --env dev registry-token",
				rootName+" secret write --env dev --file service-account.json service-account",
				"# Create the secret in its store when it is missing",
				"printf '%s' \"$TOKEN\" | "+rootName+" secret write --env dev --create registry-token",
			),
			flags: func(flags *pflag.FlagSet) {
				flags.StringVar(&writeFile, "file", "",
					"read the value from a file instead of stdin")
				flags.StringVar(&writeFrom, "from-env", "",
					"copy the value from this environment instead of reading it")
				flags.BoolVar(&create, "create", false,
					"create the secret in its store when it does not exist")
			},
			run: func(cmd *cobra.Command, args []string) error {
				return app.writeSecret(cmd, args[0], writeFile, writeFrom, create)
			},
		}),
		app.command(spec{
			use:   "generate [TARGET ...]",
			short: "Store new values of secrets",
			long: "Generate makes a new value for each secret that you name, or with --all for every secret with a\n" +
				"type, and stores it without showing it. It creates a secret that is missing in its store.\n\n" +
				"The type of a secret tells how the value is made. --type and --length override it for the\n" +
				"secrets that you name.\n\n" +
				"  - 'string', 'words', 'uuid': a random value from a cryptographically secure source. A secret without\n" +
				"    a type gets a string of 40 characters.\n" +
				"  - 'manual': you type the value twice, without echo.\n" +
				"  - 'file': the contents of a file, such as a service account key. Generate asks for its path, or\n" +
				"    reads the file of --from-file.\n" +
				"  - 'htpasswd', 'htpasswd-plain': users and passwords for basic authentication, with bcrypt hashes\n" +
				"    or, for 'htpasswd-plain', the passwords as they are after {PLAIN}. Generate asks for each user\n" +
				"    until an empty user name, or reads USER:PASSWORD lines from the file of --from-file, or from\n" +
				"    stdin with '--from-file -'.\n" +
				"  - 'csrkey': a new RSA private key of 2048 bits. Its certificate signing request is written to\n" +
				"    'TARGET.csr' in the current directory, with domain and subject of the secret. Without a\n" +
				"    domain, generate asks for them.\n\n" +
				"A secret that needs an answer needs a terminal. Without one, and in CI/CD, the command fails\n" +
				"before anything is asked or stored.\n\n" +
				"A secret that has a value is left alone: --all goes on with the others, and a secret that you\n" +
				"name fails the command before anything is stored. --replace stores new values in their place, to\n" +
				"rotate the secrets. Then restart or redeploy what reads the old values.\n\n" +
				"  - A secret without a type may hold a value that a person stored, such as a token, so --replace\n" +
				"    asks you to type its new value. Pass '--type string' for a random one.\n" +
				"  - With --all, --replace leaves out a secret that another environment, or a pattern such as\n" +
				"    pr-*, has in the same store, and says so. Name it to replace it there too.\n" +
				"  - Outside the local environment, replacing a value asks for confirmation unless --yes is\n" +
				"    given. Without a terminal, --yes is required.\n\n" +
				"--from-env copies the values of another environment instead of making them. --plan lists the\n" +
				"secrets with their methods and stores, without reading or making a value.\n\n" +
				secretNameHelp + secretEnvHelp,
			args:    cobra.ArbitraryArgs,
			targets: secretTargets,
			plan:    true,
			example: examples(
				"# Give a new secret a random password of 40 characters",
				rootName+" secret generate --env dev database-password",
				"# Store a value for every secret of dev with a type that has none",
				rootName+" secret generate --env dev --all",
				"# Rotate two secrets",
				rootName+" secret generate --env dev --replace session-key api-token",
				"# A passphrase of 8 words",
				rootName+" secret generate --env dev --type words --length 8 backup-passphrase",
				"# Store a service account key from a file",
				rootName+" secret generate --env dev --from-file key.json service-account",
				"# Store the users of basic authentication from USER:PASSWORD lines on stdin",
				rootName+" secret generate --env dev --type htpasswd --from-file - basic-auth < users.txt",
				"# List the secrets and their methods without storing anything",
				rootName+" secret generate --env dev --all --plan",
			),
			flags: func(flags *pflag.FlagSet) {
				flags.StringVar(
					&generating.kind,
					"type",
					"string",
					"the kind of value for the named secrets: string, words, uuid, manual, file, htpasswd, htpasswd-plain or csrkey",
				)
				flags.StringVar(
					&generating.fromFile,
					"from-file",
					"",
					"read the value of a file secret, or the USER:PASSWORD lines of an htpasswd secret, from this file, or from stdin with -",
				)
				flags.IntVar(
					&generating.length,
					"length",
					0,
					"the number of characters of a string, or of words, or the shortest manual value (default 40 characters, 6 words, 8)",
				)
				flags.StringVar(&generating.fromEnv, "from-env", "",
					"copy the values from this environment instead of making new ones")
				flags.BoolVar(&generating.replace, "replace", false,
					"replace the values of secrets that have one")
				flags.BoolVar(&generating.all, "all", false,
					"every secret with a type, or with --from-env every secret")
				flags.BoolVar(&generating.yes, "yes", false,
					"confirm replacing values without asking")
			},
			run: func(cmd *cobra.Command, args []string) error {
				return app.generateSecrets(cmd, args, generating)
			},
		}),
		app.command(spec{
			use:   "remove [TARGET ...]",
			short: "Delete secrets from their stores",
			long: "Remove deletes the value of each secret that you name, or with --all of every secret of the\n" +
				"environment, from its store. A secret without a value is skipped.\n\n" +
				"  - Google Secret Manager: the secret with all of its versions.\n" +
				"  - Kubernetes: the key of the secret, which stays with its other keys, or empty without any.\n" +
				"  - AWS Secrets Manager: the secret, which AWS keeps for its recovery window of 30 days.\n" +
				"  - SSM Parameter Store: the parameter.\n" +
				"  - File: the file.\n\n" +
				"--all leaves out a secret that another environment, or a pattern such as pr-*, has in the same\n" +
				"store, and a Kubernetes secret of another namespace, which Taito only reads, and says so.\n\n" +
				"Remove asks for confirmation unless --yes is given. Without a terminal, --yes is required.\n" +
				"--plan lists the secrets and their stores without deleting anything.\n\n" +
				secretNameHelp + secretEnvHelp,
			args:    cobra.ArbitraryArgs,
			targets: secretTargets,
			plan:    true,
			example: examples(
				rootName+" secret remove --env dev old-api-token",
				"# Delete every secret of a pull request environment",
				rootName+" secret remove --env pr-12 --all --yes",
				"# Show what would be deleted",
				rootName+" secret remove --env dev --all --plan",
			),
			flags: func(flags *pflag.FlagSet) {
				flags.BoolVar(&deleting.all, "all", false,
					"every secret of the environment that no other environment shares")
				flags.BoolVar(&deleting.yes, "yes", false, "confirm the deletion without asking")
			},
			run: func(cmd *cobra.Command, args []string) error {
				return app.deleteSecrets(cmd, args, deleting)
			},
		}),
		app.secretExportCommand(),
		app.secretAddCommand(),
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

	if alias, err = ops.SecretName(config, alias); err != nil {
		return err
	}

	if app.plan {
		return app.planSecret(config, alias, secretPlanOptions{output: destination})
	}

	value, err := app.providers().ReadSecret(cmd.Context(), config, alias)

	if err != nil {
		return err
	}

	if destination == "" {
		if !force && process.IsTerminal(app.Stdout) && binary(value) {
			return fmt.Errorf(
				"secret %q is binary; write it with --file=PATH, redirect stdout, or pass --force",
				alias,
			)
		}

		_, err := app.Stdout.Write(value)

		return err
	}

	return secret.WriteFile(
		filepath.Dir(destination),
		filepath.Base(destination),
		func(file io.Writer) error {
			_, err := file.Write(value)
			return err
		},
	)
}

// secretPlanOptions are the options of secret read and secret write that
// change what the command does, for its plan.
type secretPlanOptions struct {
	write bool
	// create is --create of secret write.
	create bool
	// output is the file of --file of secret read.
	output string
}

// notes words what the options add to the commands of the plan.
func (options secretPlanOptions) notes(kubernetes bool) []string {
	var notes []string

	switch {
	case options.create && kubernetes:
		notes = append(notes, "With --create the Secret is read first. When it does not exist, "+
			"it is created with kubectl create in place of the patch, after its namespace "+
			"when that does not exist either.")
	case options.create:
		notes = append(notes, "With --create a secret that the store does not have is "+
			"created first, with a further command of the tool of the store.")
	}

	if options.output != "" {
		notes = append(notes, fmt.Sprintf(
			"The value is written to the file %s, readable by you only. "+
				"A file that is there is replaced.", options.output))
	}

	return notes
}

// planSecret prints the provider commands that read or write a secret,
// and what the options of the command add to them.
func (app *App) planSecret(
	config project.Effective,
	alias string,
	options secretPlanOptions,
) error {
	path, file, err := ops.SecretFile(config, alias)

	if err != nil {
		return err
	}

	if file {
		return app.writeSecretFilePlan(config, alias, path, options)
	}

	providers := app.providers()
	step, err := providers.SecretCommand(config, alias, options.write)

	if err != nil {
		return err
	}

	steps := []process.Command{step}
	kubernetes := config.Secrets[alias].Kubernetes != nil

	// The read that --create starts with runs every time.
	if options.create && kubernetes {
		read, err := providers.SecretCommand(config, alias, false)

		if err != nil {
			return err
		}

		steps = []process.Command{read, step}
	}

	plan := newProcessPlan(config, app.planToolsImage(steps), steps)
	plan.Notes = options.notes(kubernetes)

	return app.writePlan(plan)
}

func (app *App) writeSecret(cmd *cobra.Command, alias, source, from string, create bool) error {
	input := app.Stdin

	if from != "" && cmd.Flags().Changed("file") {
		return usageErrorf(cmd, "give the value with --file or --from-env, not both")
	}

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

	if alias, err = ops.SecretName(config, alias); err != nil {
		return err
	}

	var copied project.Effective

	if from != "" {
		if from == config.Environment {
			return usageErrorf(cmd, "--from-env %s is the environment of the command; name another",
				from)
		}

		if copied, err = app.resolveFor(from); err != nil {
			return err
		}
	}

	if from != "" && project.SameSecret(copied, config, alias) {
		return fmt.Errorf(
			"secret %q of %s is the same secret in the same store as that of %s; there is nothing to copy",
			alias,
			config.Environment,
			from,
		)
	}

	// A plan does not wait for a value on stdin.
	if app.plan && from != "" {
		item := secretMethod{alias: alias, ref: config.Secrets[alias]}

		return app.writeSecretListPlan(config, "copy:"+from, []secretMethod{item}, true)
	}

	if app.plan {
		return app.planSecret(config, alias, secretPlanOptions{write: true, create: create})
	}

	// What is wrong with the command comes before the wait for a value.
	providers := app.providers()

	if err := providers.CheckWriteSecret(config, alias, create); err != nil {
		return err
	}

	if from != "" {
		value, err := providers.ReadSecret(cmd.Context(), copied, alias)

		if err != nil {
			return fmt.Errorf("read secret %q of %s: %w", alias, from, err)
		}

		if err := providers.WriteSecret(cmd.Context(), config, alias, value, create); err != nil {
			return err
		}

		return ui.Write(app.Stderr, ui.Text(fmt.Sprintf(
			"Copied secret %q from %s to %s.", alias, from, config.Environment,
		)))
	}

	// At a terminal, reading stdin would wait without a word.
	if !cmd.Flags().Changed("file") && stdinIsTerminal(app.Stdin) && !ciMode() {
		value, err := app.typedValue(cmd.Context(), alias, 1)

		if err != nil {
			return err
		}

		if err := providers.WriteSecret(cmd.Context(), config, alias, value, create); err != nil {
			return err
		}

		return ui.Write(
			app.Stderr,
			ui.Text(fmt.Sprintf("Stored a new value of secret %q.", alias)),
		)
	}

	data, err := app.readPiped(cmd.Context(), input, "--file PATH")

	if err != nil {
		return fmt.Errorf("read secret input: %w", err)
	}

	return providers.WriteSecret(cmd.Context(), config, alias, data, create)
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

// secretFilePlan is the plan of a secret command for a secret in a file:
// the file that it reads or writes, without the value.
type secretFilePlan struct {
	SchemaVersion int    `json:"schemaVersion"`
	ConfigPath    string `json:"configPath"`
	Environment   string `json:"environment,omitempty"`
	Secret        string `json:"secret"`
	Operation     string `json:"operation"`
	File          string `json:"file"`
	// Create tells that a write creates the file when it is not there.
	Create bool `json:"create,omitempty"`
	// Output is the file that a read writes the value to.
	Output string `json:"output,omitempty"`
}

func (app *App) writeSecretFilePlan(
	config project.Effective,
	alias, path string,
	options secretPlanOptions,
) error {
	plan := secretFilePlan{
		SchemaVersion: 1, ConfigPath: config.Path, Environment: config.Environment,
		Secret: alias, Operation: "read", File: path,
		Create: options.create, Output: options.output,
	}
	label := "# Read file"

	if options.write {
		plan.Operation, label = "write", "# Write file"
	}

	return app.write(plan, func(out io.Writer) error {
		text := newReport(out)
		text.line("# Configuration", plan.ConfigPath)
		text.line("# Environment", plan.Environment)
		text.line("# Secret", alias)
		text.line(label, path)

		if plan.Create {
			text.line("# Create", "the file, when it does not exist")
		}

		if plan.Output != "" {
			text.line("# Write file", plan.Output+" (replaced when it exists)")
		}

		return text.flush()
	})
}
