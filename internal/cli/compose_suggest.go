package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/TaitoUnited/taito-go/internal/fsutil"
	"github.com/TaitoUnited/taito-go/internal/ops"
	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/ui"
)

// composeSuggestCommand prints what a project could move from its
// Compose files to compose.services.
func (app *App) composeSuggestCommand() *cobra.Command {
	write := false

	return app.command(spec{
		flags: func(flags *pflag.FlagSet) {
			flags.BoolVar(&write, "write", false,
				"make the changes in "+project.ConfigName+" and the Compose files")
		},
		use:   "suggest",
		short: "Suggest compose.services settings from the Compose files",
		args:  cobra.NoArgs,
		long: "Suggest reads the Compose files of local and finds what they repeat from " + project.ConfigName + ": the\n" +
			"secrets of services whose files are those of file secrets, and the published port of a service\n" +
			"that runs a database with a local proxy. It prints the compose.services section that provides\n" +
			"them instead, and the lines to remove from the Compose files. It changes no file: adopt as much\n" +
			"of the suggestion as you like, one service at a time. '" + rootName + " config validate' then tells\n" +
			"when " + project.ConfigName + " and a Compose file still set the same thing.\n\n" +
			"With --write it makes the changes: it adds the services to the compose section of local, in\n" +
			project.ConfigName + " or the part that has it, and removes the lines from the Compose files, with a\n" +
			"list that this leaves empty. It keeps the comments and the layout of the files. It then checks\n" +
			"the configuration, and puts the files back as they were when the check fails. Review the\n" +
			"result with git diff.",
		example: examples(
			rootName+" compose suggest",
			"# Make the changes",
			rootName+" compose suggest --write",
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

			if write {
				return app.writeComposeSuggestion(config, suggestion)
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

					if removal.Manual {
						removal.What += " (on a line with entries that stay)"
					}

					blocks = append(blocks, ui.Text(lines+"  "+removal.What))
				}
			}

			blocks = append(blocks, ui.Text(""), ui.Paragraph{
				Text: "Make these changes with '" + rootName + " compose suggest --write', or by hand, and " +
					"check the result with '" + rootName + " config validate' and '" + rootName +
					" compose config'.",
			})

			return ui.Write(app.Stdout, blocks...)
		},
	})
}

// writeComposeSuggestion makes the changes of suggestion in the files of
// the project, checks the configuration that results, and puts the files
// back when it is not valid.
func (app *App) writeComposeSuggestion(
	config project.Effective,
	suggestion ops.ComposeSuggestion,
) error {
	changes, err := suggestion.Changes(config)

	if err != nil {
		return fmt.Errorf("compose suggest --write changed nothing: %w", err)
	}

	restore := func() error {
		var problems []error

		for _, change := range changes {
			problems = append(problems, writeFileContent(change.Path, change.Before))
		}

		return errors.Join(problems...)
	}

	for _, change := range changes {
		if err := writeFileContent(change.Path, change.After); err != nil {
			return errors.Join(
				fmt.Errorf("compose suggest --write: %w; the files are as they were", err),
				restore(),
			)
		}
	}

	if err := checkComposeSuggestion(config.Path); err != nil {
		return errors.Join(
			fmt.Errorf(
				"compose suggest --write changed nothing: the configuration would not be valid: %w; "+
					"make the changes by hand",
				err,
			),
			restore(),
		)
	}

	blocks := []ui.Block{ui.Heading("Changed")}

	for _, change := range changes {
		blocks = append(blocks, ui.Text(change.Name+"  "+change.What))
	}

	blocks = append(blocks, ui.Text(""), ui.Paragraph{
		Text: "Review the changes with git diff. '" + rootName + " compose start' then recreates the " +
			"containers whose configuration changed.",
	})

	return ui.Write(app.Stdout, blocks...)
}

// checkComposeSuggestion validates the configuration at path as it is
// now, with compose.services of local against the Compose files.
func checkComposeSuggestion(path string) error {
	file, err := project.LoadFile(path)

	if err != nil {
		return err
	}

	if err := file.Validate(); err != nil {
		return err
	}

	config, err := file.Resolve(project.LocalEnvironment)

	if err != nil {
		return err
	}

	_, err = ops.ComposeGenerated(config)

	return err
}

// writeFileContent replaces the content of a file that exists, and keeps
// its mode.
func writeFileContent(path string, data []byte) error {
	info, err := os.Stat(path)

	if err != nil {
		return err
	}

	return fsutil.WriteAtomic(path, info.Mode().Perm(), func(out io.Writer) error {
		_, err := out.Write(data)

		return err
	})
}
