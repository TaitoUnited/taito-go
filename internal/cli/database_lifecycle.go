package cli

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/TaitoUnited/taito-go/internal/database"
	"github.com/TaitoUnited/taito-go/internal/project"
)

// confirmHelp tells how the commands that change a database confirm it.
const confirmHelp = "It asks for confirmation unless --yes is given; without a terminal, --yes is required."

func (app *App) databaseLifecycleCommand(use, short, example string) *cobra.Command {
	var yes, drop bool

	return app.command(spec{
		use:     use,
		short:   short,
		example: example,
		args:    cobra.ExactArgs(1),
		plan:    true,
		targets: databaseTargets,
		flags: func(flags *pflag.FlagSet) {
			flags.BoolVar(&yes, "yes", false, "confirm the change without asking")

			if strings.HasPrefix(use, "users ") {
				flags.BoolVar(&drop, "drop", false,
					"drop the users instead, once their database is dropped")
			}
		},
		runConfig: func(cmd *cobra.Command, args []string, config project.Effective) error {
			alias := args[0]
			providers := app.providers()
			operation := cmd.Name()

			if drop {
				operation = "drop-users"
			}

			steps, err := providers.DatabaseLifecycle(
				cmd.Context(),
				config,
				alias,
				operation,
				false,
			)

			if err != nil {
				return err
			}

			if app.plan {
				return app.planDatabase(config, alias, steps)
			}

			if !yes {
				// The address that the command connects to, which for a
				// local proxy is not host.
				db := config.Databases[alias]
				host, port := db.ClientEndpoint()
				address := net.JoinHostPort(host, strconv.Itoa(port))

				// The address of a proxy is the same for every environment.
				where := fmt.Sprintf("database %q at %s (%s)", db.Name, address, config.Environment)
				change := cmd.Name() + " " + where

				switch operation {
				case "users":
					change = "create or update the users of " + where

					if !db.Roles.Manager.Managed() {
						change = "grant the privileges of the users of " + where
					}
				case "drop-users":
					change = "drop the users of " + where
				}

				if err := app.confirmChange(cmd, change); err != nil {
					return err
				}
			}

			steps, err = providers.DatabaseLifecycle(cmd.Context(), config, alias, operation, true)

			if err != nil {
				return err
			}

			ctx := cmd.Context()

			switch operation {
			case "drop", "recreate", "drop-users":
				ctx = destructive(ctx)
			}

			return app.throughProxy(ctx, config, alias, func(ctx context.Context) error {
				// MySQL lists the sessions to kill, and kills them.
				if config.Databases[alias].Dialect == "mysql" && cmd.Name() == "kill" {
					return database.RunMySQLKill(ctx, app.Runner, app.streams(), steps[0], steps[1])
				}

				return app.execute(ctx, config, steps)
			})
		},
	})
}
