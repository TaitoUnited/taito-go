package cli

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	taitogo "github.com/TaitoUnited/taito-go"
	"github.com/TaitoUnited/taito-go/internal/ui"
)

func (app *App) versionCommand() *cobra.Command {
	var notes bool

	return app.command(spec{
		use:   "version",
		short: "Print the version of Taito Go",
		args:  cobra.NoArgs,
		json:  true,
		long: "Version prints the release version of Taito Go: in a terminal with the name of Taito Go in\n" +
			"large letters, and elsewhere as the version alone. --notes prints the release notes instead.\n" +
			"With --output json it prints an object with 'version' and, when known, the 'revision' that the\n" +
			"binary was built from.",
		example: examples(
			rootName+" version",
			rootName+" version --output json",
			rootName+" version --notes",
		),
		flags: func(flags *pflag.FlagSet) {
			flags.BoolVar(&notes, "notes", false, "show the release changelog")
		},
		run: func(cmd *cobra.Command, _ []string) error {
			if notes && app.jsonOutput() {
				return usageErrorf(cmd, "--notes does not support --output json")
			}

			// The release notes are built into the binary, so that they
			// match it and need no checkout or bundle.
			if notes {
				_, err := app.Stdout.Write(taitogo.Changelog)

				return err
			}

			// The release version stamped at build time, as taito --version
			// prints it, not a heading of the changelog.
			report := struct {
				SchemaVersion int    `json:"schemaVersion"`
				Version       string `json:"version"`
				Revision      string `json:"revision,omitempty"`
			}{1, runtimeVersion, revision()}

			return app.write(report, func(out io.Writer) error {
				if !ui.Terminal(out) {
					_, err := fmt.Fprintln(out, runtimeVersion)

					return err
				}

				details := &ui.Fields{}
				details.Add("Version", runtimeVersion)

				if revision := revision(); revision != "" {
					details.Add("Revision", revision)
				}

				return ui.Write(out, ui.Banner{Word: brandWord}, ui.Text(""), details)
			})
		},
	})
}
