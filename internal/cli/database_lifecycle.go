package cli

import (
	"context"
	"fmt"
	"net"
	"strconv"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/TaitoUnited/taito-go/internal/project"
)

// confirmHelp tells how the commands that change a database confirm it.
const confirmHelp = "It asks for confirmation unless --yes is given; without a terminal, --yes is required."

func (app *App) databaseLifecycleCommand(use, short, example string) *cobra.Command {
	var yes bool

	return app.command(spec{
		use: use, short: short, example: example, args: cobra.ExactArgs(1), plan: true, targets: databaseTargets,
		flags: func(flags *pflag.FlagSet) {
			flags.BoolVar(&yes, "yes", false, "confirm the change without asking")
		},
		runConfig: func(cmd *cobra.Command, args []string, config project.Effective) error {
			alias := args[0]
			providers := app.providers()
			steps, err := providers.DatabaseLifecycle(cmd.Context(), config, alias, cmd.Name(), false)

			if err != nil {
				return err
			}

			if app.plan {
				return app.execute(cmd.Context(), config, steps)
			}

			if !yes {
				// The address that the command connects to, which for a
				// local proxy is not host.
				db := config.Databases[alias]
				host, port := db.ClientEndpoint()
				address := net.JoinHostPort(host, strconv.Itoa(port))

				if err := app.confirmChange(cmd, fmt.Sprintf("%s database %q at %s", cmd.Name(), db.Name, address)); err != nil {
					return err
				}
			}

			steps, err = providers.DatabaseLifecycle(cmd.Context(), config, alias, cmd.Name(), true)

			if err != nil {
				return err
			}

			return app.throughProxy(cmd.Context(), config, alias, func(ctx context.Context) error {
				return app.execute(ctx, config, steps)
			})
		},
	})
}
