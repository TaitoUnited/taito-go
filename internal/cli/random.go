package cli

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/TaitoUnited/taito-go/internal/secret/generate"
)

func (app *App) randomCommand() *cobra.Command {
	action := func(use, short string, args cobra.PositionalArgs, example string) *cobra.Command {
		return app.command(spec{
			use: use, short: short, args: args, example: example, json: true,
			run: func(cmd *cobra.Command, args []string) error {
				value, err := generate.Random(cmd.Name(), args)

				if err != nil {
					return asUsageError(cmd, err)
				}

				return app.write(struct {
					SchemaVersion int    `json:"schemaVersion"`
					Value         string `json:"value"`
				}{SchemaVersion: 1, Value: value}, func(out io.Writer) error {
					_, err := fmt.Fprintln(out, value)
					return err
				})
			},
		})
	}

	return app.group(
		"random",
		"Generate a random value",
		described(
			"String prints a random string of letters and digits with one symbol, from a cryptographically\n"+
				"secure source, such as for a password.",
			action("string [LENGTH]", "Print a random string", cobra.MaximumNArgs(1), examples(
				"# 40 characters by default, at most 4096",
				rootName+" random string",
				rootName+" random string 64",
			)),
		),
		described(
			"Words prints random words joined with hyphens, such as for a passphrase that is easy to type.",
			action("words [COUNT]", "Print a random passphrase", cobra.MaximumNArgs(1), examples(
				"# 6 words by default, at most 256",
				rootName+" random words",
				rootName+" random words 8",
			)),
		),
		described("UUID prints a random version 4 UUID.",
			action("uuid", "Print a random UUID", cobra.NoArgs, examples(
				rootName+" random uuid",
				rootName+" random uuid --output json",
			))),
	)
}
