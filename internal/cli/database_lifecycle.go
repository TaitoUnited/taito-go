package cli

import (
	"fmt"
	"net"
	"strconv"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/TaitoUnited/taito-cli/internal/process"
	"github.com/TaitoUnited/taito-cli/internal/project"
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
			step, err := providers.DatabaseLifecycle(cmd.Context(), config, alias, cmd.Name(), false)

			if err != nil {
				return err
			}

			if app.plan {
				return app.execute(cmd.Context(), config, []process.Command{step})
			}

			if !yes {
				db := config.Databases[alias]
				address := net.JoinHostPort(db.Host, strconv.Itoa(db.TCPPort()))

				if err := app.confirmChange(cmd, fmt.Sprintf("%s database %q at %s", cmd.Name(), db.Name, address)); err != nil {
					return err
				}
			}

			step, err = providers.DatabaseLifecycle(cmd.Context(), config, alias, cmd.Name(), true)

			if err != nil {
				return err
			}

			return app.execute(cmd.Context(), config, []process.Command{step})
		},
	})
}
