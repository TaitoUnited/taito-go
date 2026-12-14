package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/TaitoUnited/taito-go/internal/bridge"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/pkg/ext"
)

// extSecretCommand reads and sets the secrets of the running step through
// the step protocol: values come from the secretEnv variables of the step
// and go to its output file, never through arguments.
func (app *App) extSecretCommand() *cobra.Command {
	return app.group("secret", "Read and set secrets of the running step",
		app.command(spec{
			use:   "get NAME",
			short: "Print the value of a secret of the step",
			long: "Get prints the value of a secret that the step declares in its secretEnv, followed by a newline.\n" +
				"An empty secret prints an empty line. A secret that the command did not fetch is an error.",
			example: examples(
				"# With secretEnv: [VAULT_TOKEN=vault-token] in the step",
				"token=$("+rootName+" ext secret get vault-token)",
			),
			args: cobra.ExactArgs(1),
			run: func(_ *cobra.Command, args []string) error {
				secret, err := stepSecret(args[0])

				if err != nil {
					return err
				}

				value, err := secret.Value()

				if err != nil {
					return err
				}

				_, err = fmt.Fprintln(app.Stdout, value)

				return err
			},
		}),
		app.command(spec{
			use:   "set NAME",
			short: "Set a secret of the project to the value on stdin",
			long: "Set reads a value from stdin and records it as the new value of a secret of the step, without\n" +
				"passing it through arguments; one trailing newline is dropped. The workflow saves it to the secret\n" +
				"store after the step, as the Taito CLI 1.x 'taito env apply' does. The value is stored as given: the secret\n" +
				"method of the configuration, such as random, does not apply.",
			example: examples(
				"vault read -field=token secret/ci | " + rootName + " ext secret set vault-token",
			),
			args: cobra.ExactArgs(1),
			run: func(_ *cobra.Command, args []string) error {
				if _, err := stepSecret(args[0]); err != nil {
					return err
				}

				data, err := io.ReadAll(app.Stdin)

				if err != nil {
					return err
				}

				value := strings.TrimSuffix(strings.TrimSuffix(string(data), "\n"), "\r")
				out, err := ext.OpenOutput()

				if err != nil {
					return err
				}

				return errors.Join(out.Secret(args[0], "", value), out.Close())
			},
		}),
	)
}

// stepSecret returns a secret of the running step's context.
func stepSecret(name string) (ext.Secret, error) {
	invocation, err := ext.ReadContext()

	if err != nil {
		return ext.Secret{}, err
	}

	return invocation.LookupSecret(name)
}

// databaseEnv is the output of 'taito ext database env': the settings and
// the user of a role, with its password for --password.
type databaseEnv struct {
	SchemaVersion int `json:"schemaVersion"`
	ext.Database

	Username string `json:"username"`
	Password string `json:"password,omitempty"`
}

func (app *App) extDatabaseCommand() *cobra.Command {
	var password bool
	var role string

	return app.group("database", "Read the database settings of the running step",
		app.command(spec{
			use:   "env [TARGET]",
			short: "Print the connection settings of a database as shell exports",
			long: "Env prints the type, name, host, port and username of a database of the step as export lines,\n" +
				"such as 'export database_host=127.0.0.1', for eval in a step script. --role=manager gives the manager user, which owns the schema, such as\n" +
				"for migrations, instead of the application user. --password adds the password of the user, whose\n" +
				"secret the step must declare in secretEnv.",
			example: examples(
				"eval \"$("+rootName+" ext database env)\"",
				"# The manager user and its password, for migrations",
				"eval \"$("+rootName+" ext database env --role manager --password database)\"",
				rootName+" ext database env --output json",
			),
			args: cobra.MaximumNArgs(1),
			json: true,
			flags: func(flags *pflag.FlagSet) {
				flags.BoolVar(&password, "password", false, "include the password")
				flags.StringVar(&role, "role", "app", "database user: app or manager")
			},
			run: func(cmd *cobra.Command, args []string) error {
				if role != "app" && role != "manager" {
					return usageErrorf(cmd, "--role must be app or manager")
				}

				invocation, err := ext.ReadContext()

				if err != nil {
					return err
				}

				database, err := invocation.LookupDatabase(strings.Join(args, ""))

				if err != nil {
					return err
				}

				settings, passwordSecret := databaseEnv{
					SchemaVersion: 1,
					Database:      database,
					Username:      database.User,
				}, database.PasswordSecret

				if role == "manager" {
					settings.Username, passwordSecret = database.ManagerUser, database.ManagerPasswordSecret
				}

				if password {
					secret, err := invocation.LookupSecret(passwordSecret)

					if err != nil {
						return err
					}

					if settings.Password, err = secret.Value(); err != nil {
						return err
					}
				}

				return app.write(settings, func(out io.Writer) error {
					exports := [][2]string{
						{"type", settings.Type}, {"name", settings.Name}, {"host", settings.Host},
						{"port", settings.Port}, {"username", settings.Username},
					}

					if password {
						exports = append(exports, [2]string{"password", settings.Password})
					}

					var text strings.Builder

					for _, export := range exports {
						fmt.Fprintf(
							&text,
							"export database_%s=%s\n",
							export[0],
							process.Quote(export[1]),
						)
					}

					_, err := io.WriteString(out, text.String())

					return err
				})
			},
		}),
	)
}

// quoteOneLine quotes args for Bash like process.QuoteArgs, but writes the
// line breaks of an argument as $'...' escapes, so that the command stays
// on one line.
func quoteOneLine(args []string) string {
	quoted := make([]string, len(args))

	for index, arg := range args {
		if !strings.ContainsAny(arg, "\n\r") {
			quoted[index] = process.Quote(arg)
			continue
		}

		escaped := strings.NewReplacer(`\`, `\\`, `'`, `\'`, "\n", `\n`, "\r", `\r`).Replace(arg)
		quoted[index] = "$'" + escaped + "'"
	}

	return strings.Join(quoted, " ")
}

func (app *App) extRunOnHostCommand() *cobra.Command {
	var background bool

	return app.command(spec{
		use:   "run-on-host COMMAND [ARG ...]",
		short: "Run a command on the host from the tools container",
		long: "Run-on-host lets a step that runs in the Taito CLI tools container run a command on your computer,\n" +
			"such as docker or a browser. In the tools container the command runs on the host after Taito exits\n" +
			"successfully, in the terminal, or at once in a background shell with --background. On the host and\n" +
			"in CI/CD it runs at once. Docker commands of remote environments with taito_host run at once on\n" +
			"that host over ssh, in taito_host_dir.",
		example: examples(
			rootName+" ext run-on-host docker compose up --detach",
			"# Options of run-on-host go before COMMAND",
			rootName+" ext run-on-host --background open http://localhost:8080",
		),
		args:        cobra.MinimumNArgs(1),
		passthrough: true,
		flags: func(flags *pflag.FlagSet) {
			flags.BoolVar(&background, "background", false,
				"run at once in a background shell on the host")
		},
		run: func(cmd *cobra.Command, args []string) error {
			queue, line := os.Getenv("taito_run_fg"), "("+process.QuoteArgs(args)+")"

			if background {
				// The background shell reads one request per line.
				queue, line = os.Getenv("taito_run"), quoteOneLine(args)
			}

			streams := process.IO{Stdin: app.Stdin, Stdout: app.Stdout, Stderr: app.Stderr}
			remote, onRemote, err := bridge.RemoteHostCommand(os.Getenv, args)

			switch {
			case err != nil:
				return err
			case onRemote:
				return app.Runner.Run(cmd.Context(), remote, streams)
			case queue == "" || ciMode():
				return app.Runner.Run(cmd.Context(), process.New("", args...), streams)
			}

			// The launcher creates the queues; a missing one is an error.
			file, err := os.OpenFile(queue, os.O_WRONLY|os.O_APPEND, 0)

			if err != nil {
				return fmt.Errorf("queue the host command: %w", err)
			}

			_, err = fmt.Fprintln(file, line)

			return errors.Join(err, file.Close())
		},
	})
}
