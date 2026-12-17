package database

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/TaitoUnited/taito-go/internal/process"
)

const postgresStatusQuery = `SELECT usename, pid, state, backend_start,
       now() - query_start AS query_duration
FROM pg_stat_activity
WHERE datname = current_database()
ORDER BY backend_start, pid`

// mysqlStatusQuery lists the sessions of the database of the connection,
// without the text of their statements, which may hold values such as
// passwords. A user without the PROCESS privilege sees only its own.
const mysqlStatusQuery = `SELECT ID AS id, USER AS user, HOST AS host, COMMAND AS command, STATE AS state, TIME AS seconds
FROM information_schema.PROCESSLIST
WHERE DB = DATABASE()
ORDER BY ID`

type Credentials struct {
	User     string
	Password string
}

type Connection struct {
	Directory string
	Host      string
	Port      string
	Name      string
	Credentials
	// PasswordConfigured tells that the configuration has a password for
	// the user, which a connection for a plan leaves out. Without a
	// password and without it, the MySQL client asks for one.
	PasswordConfigured bool
	// OptionFile tells that the MySQL client finds a password of its own,
	// in ~/.my.cnf, ~/.mylogin.cnf or MYSQL_PWD, so that a connection
	// without a password does not ask for one: -p would make the client
	// ask, and ignore that password.
	OptionFile  bool
	MySQLTLS    *MySQLTLS
	Environment []string
}

// MySQLTLS configures the TLS of a MySQL client: an --ssl-mode such as
// PREFERRED, or the certificates of a required TLS connection.
type MySQLTLS struct {
	Mode        string
	CA          string
	Certificate string
	Key         string
}

func (tls *MySQLTLS) options() []string {
	if tls == nil {
		return nil
	}

	if tls.Mode != "" {
		return []string{"--ssl-mode=" + tls.Mode}
	}

	options := []string{"--ssl-ca=" + tls.CA}

	if tls.Certificate != "" || tls.Key != "" {
		options = append(options, "--ssl-cert="+tls.Certificate, "--ssl-key="+tls.Key)
	}

	return options
}

type Request struct {
	Dialect   string
	Operation string
	File      string
	Username  string
	Options   []string
	// SingleTransaction runs a PostgreSQL import in one transaction, so
	// that a failing statement leaves the database unchanged.
	SingleTransaction bool
	Runner            process.Runner
	Streams           process.IO
}

// Run runs the database client for the request on connection.
func (request Request) Run(ctx context.Context, connection Connection) error {
	request.File = request.path(connection)
	command := request.client(connection)
	runner := process.Use(request.Runner)

	switch request.Operation {
	case "dump":
		if request.Streams.Stderr != nil {
			fmt.Fprintf(request.Streams.Stderr, "Dumping database to %s\n", request.File)
		}

		return writeDatabaseDump(
			ctx,
			runner,
			request.Streams,
			request.File,
			command,
			request.Dialect,
		)
	case "import":
		if request.Dialect == "mysql" {
			file, err := os.Open(request.File)

			if err != nil {
				return fmt.Errorf("open database import: %w", err)
			}

			defer file.Close()

			command.Stdin = file
		}
	}

	return runner.Run(ctx, command, request.Streams)
}

// Command returns the client command that Run runs on connection, for
// plans. Two things are not part of the command: a PostgreSQL dump is
// staged next to the file and renamed when it succeeds, and the MySQL
// clients write a dump to the file from stdout and read an import from it
// on stdin.
func (request Request) Command(connection Connection) process.Command {
	request.File = request.path(connection)
	command := request.client(connection)

	if request.Operation == "dump" && request.Dialect == "postgres" {
		command = command.With("-f", request.File)
	}

	return command
}

// path returns the file of the request, resolved against the directory of
// connection.
func (request Request) path(connection Connection) string {
	if request.File != "" && connection.Directory != "" && !filepath.IsAbs(request.File) {
		return filepath.Join(connection.Directory, request.File)
	}

	return request.File
}

func Parse(args []string) (Request, error) {
	if len(args) < 2 || (args[0] != "postgres" && args[0] != "mysql") {
		return Request{}, fmt.Errorf("expected a PostgreSQL or MySQL operation")
	}

	request := Request{Dialect: args[0], Operation: args[1]}
	args = args[2:]

	switch request.Operation {
	case "connect":
	case "status", "kill":
		if len(args) > 1 {
			return Request{}, fmt.Errorf("db %s accepts an optional username", request.Operation)
		}
	case "dump", "import", "restore":
		if request.Operation == "restore" && request.Dialect != "postgres" {
			return Request{}, fmt.Errorf("db restore requires PostgreSQL")
		}

		if len(args) == 0 || args[0] == "" {
			return Request{}, fmt.Errorf("db %s requires a file", request.Operation)
		}

		request.File = args[0]
		args = args[1:]
	default:
		return Request{}, fmt.Errorf("unknown database operation %q", request.Operation)
	}

	if len(args) != 0 && args[0] != "--" {
		request.Username = args[0]
		args = args[1:]
	}

	if len(args) != 0 {
		// connect passes the arguments after the username to the client.
		if args[0] == "--" {
			args = args[1:]
		} else if request.Operation != "connect" {
			return Request{}, fmt.Errorf("put database client options after --")
		}

		request.Options = args
	}

	return request, nil
}

func (request Request) client(connection Connection) process.Command {
	options := request.Options

	if request.SingleTransaction {
		options = append([]string{"--single-transaction"}, options...)
	}

	return clientCommand(request.Dialect, request.Operation, request.File, options, connection)
}

// clientCommand returns the database client command of an operation, such
// as psql or mysqldump, on connection. An empty operation runs the plain
// client, which reads SQL on stdin.
func clientCommand(
	dialect, operation, file string,
	options []string,
	connection Connection,
) process.Command {
	database, host, port := connection.Name, connection.Host, connection.Port

	var argv []string
	var clientName, passwordVariable string

	credentials := connection.Credentials

	if dialect == "postgres" {
		clientName, passwordVariable = "psql", "PGPASSWORD"
		argv = []string{"-h", host, "-p", port, "-d", database, "-U", credentials.User}

		switch operation {
		case "connect":
			if _, err := exec.LookPath("pgcli"); err == nil {
				clientName = "pgcli"
			}
		case "status":
			argv = append(argv, "-X", "-v", "ON_ERROR_STOP=1", "-c", postgresStatusQuery)
		case "dump":
			clientName = "pg_dump"
		case "import":
			// Stop at the first failing statement and exit non-zero; mysql
			// in batch mode does that without --force.
			argv = append(argv, "-v", "ON_ERROR_STOP=1", "-f", file)
		case "restore":
			clientName = "pg_restore"
		}

		argv = append(argv, options...)

		if operation == "restore" {
			argv = append(argv, "--", file)
		}
	} else {
		clientName, passwordVariable = "mysql", "MYSQL_PWD" //nolint:gosec // environment variable name, not a credential

		if operation == "dump" {
			clientName = "mysqldump"

			argv = append(argv, "--single-transaction", "--quick", "--lock-tables=false")
		}

		argv = append(argv, connection.MySQLTLS.options()...)

		// Without a password in the configuration the client asks for one,
		// as psql does by itself, unless it has one of its own. A plan
		// leaves a configured password out, and must not show the prompt
		// that the run does not have.
		if credentials.Password == "" && !connection.PasswordConfigured && !connection.OptionFile {
			argv = append(argv, "-p")
		}

		// Without the protocol the client takes the host localhost as its
		// Unix socket and ignores the port: another server, or none.
		argv = append(argv, "--protocol=TCP", "-h", host, "-P", port)

		if operation == "dump" {
			argv = append(argv, "-u", credentials.User)
			argv = append(argv, options...)
			argv = append(argv, "--", database)
		} else {
			argv = append(argv, "-D", database, "-u", credentials.User)

			if operation == "status" {
				argv = append(argv, "--table", "--execute", mysqlStatusQuery)
			}

			argv = append(argv, options...)
		}
	}

	command := process.New(connection.Directory, clientName).With(argv...)
	command.Environment = connection.Environment
	command.Secrets = passwordSecret(passwordVariable, credentials.Password)

	return command
}

// MySQLOptionFile reports whether the MySQL client may find a password of
// its own for the user running taito: MYSQL_PWD is set, or the home
// directory has ~/.my.cnf or ~/.mylogin.cnf. Tools in a container see
// neither, so a project that runs its tools there needs a password setting.
func MySQLOptionFile(lookupEnv func(string) (string, bool)) bool {
	if _, set := lookupEnv("MYSQL_PWD"); set {
		return true
	}

	home, err := os.UserHomeDir()

	if err != nil {
		return false
	}

	for _, name := range []string{".my.cnf", ".mylogin.cnf"} {
		if _, err := os.Stat(filepath.Join(home, name)); err == nil {
			return true
		}
	}

	return false
}

// passwordSecret sets variable to password, or leaves it unset without a
// password so that the client can use its own password file, such as
// ~/.pgpass or ~/.my.cnf.
func passwordSecret(variable, password string) []string {
	if password == "" {
		return nil
	}

	return []string{variable + "=" + password}
}
