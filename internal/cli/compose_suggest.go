package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/TaitoUnited/taito-go/internal/ops"
	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/ui"
)

// composeSuggestCommand prints what a project could move from its
// Compose files to compose.services.
func (app *App) composeSuggestCommand() *cobra.Command {
	return app.command(spec{
		use:   "suggest",
		short: "Suggest compose.services settings from the Compose files",
		args:  cobra.NoArgs,
		long: "Suggest reads the Compose files of local and finds what they repeat from " + project.ConfigName + ": the\n" +
			"secrets of services whose files are those of file secrets, and the published port of a service\n" +
			"that runs a database with a local proxy. It prints the compose.services section that provides\n" +
			"them instead, and the lines to remove from the Compose files. It changes no file: adopt as much\n" +
			"of the suggestion as you like, one service at a time. '" + rootName + " config validate' then tells\n" +
			"when " + project.ConfigName + " and a Compose file still set the same thing.",
		example: examples(
			rootName + " compose suggest",
		),
		runConfig: func(cmd *cobra.Command, _ []string, config project.Effective) error {
			if config.Environment != project.LocalEnvironment {
				return usageErrorf(
					cmd,
					"compose suggest reads the Compose files of local; leave out --env %s",
					config.Environment,
				)
			}

			suggestion, err := ops.SuggestComposeServices(config)

			if err != nil {
				return err
			}

			if len(suggestion.Services) == 0 {
				return ui.Write(app.Stdout, ui.Paragraph{
					Text: "Nothing to move: no service of the Compose files mounts the file of a file secret of " +
						project.ConfigName + ", or runs a database of it that has a local proxy.",
				})
			}

			section, err := suggestion.YAML()

			if err != nil {
				return err
			}

			blocks := []ui.Block{
				ui.Heading("Add to " + project.ConfigName),
				ui.Text(strings.TrimRight(section, "\n")),
			}

			if len(suggestion.Removals) > 0 {
				blocks = append(blocks, ui.Text(""), ui.Heading("Remove from the Compose files"))

				for _, removal := range suggestion.Removals {
					lines := fmt.Sprintf("%s:%d", removal.File, removal.Line)

					if removal.Last > removal.Line {
						lines += fmt.Sprintf("-%d", removal.Last)
					}

					blocks = append(blocks, ui.Text(lines+"  "+removal.What))
				}
			}

			blocks = append(blocks, ui.Text(""), ui.Paragraph{
				Text: "Remove a list that this leaves empty too. Then run '" + rootName +
					" config validate' and '" + rootName + " compose config' to check the result.",
			})

			return ui.Write(app.Stdout, blocks...)
		},
	})
}
