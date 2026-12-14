package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	taitogo "github.com/TaitoUnited/taito-go"
	"github.com/TaitoUnited/taito-go/internal/bridge"
	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/ui"
)

func (app *App) readmeCommand() *cobra.Command {
	return app.command(spec{
		use:   "readme",
		short: "Print the project README",
		args:  cobra.NoArgs,
		long: "Readme prints the README.md of the project: the one in the nearest directory, from the working\n" +
			"directory up, that has a taito.yaml or taito-config.sh.",
		example: examples(
			rootName+" readme",
			rootName+" readme | less",
		),
		run: func(*cobra.Command, []string) error {
			directory, err := app.workDir()

			if err == nil {
				directory, err = project.Directory(directory)
			}

			if err != nil {
				return err
			}

			data, err := os.ReadFile(filepath.Join(directory, "README.md"))

			if err != nil {
				return fmt.Errorf("read project README: %w", err)
			}

			_, err = app.Stdout.Write(data)

			return err
		},
	})
}

func (app *App) versionCommand() *cobra.Command {
	var notes bool

	return app.command(spec{
		use:   "version",
		short: "Print the version of Taito CLI",
		args:  cobra.NoArgs,
		json:  true,
		long: "Version prints the release version of Taito CLI: in a terminal with the name of Taito CLI in\n" +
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

			// The stamped release version, as taito --version prints it. The
			// changelog's newest heading is the last 1.x release, not this build.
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

// containerRunner returns the launcher that runs Bash commands in the tools
// container, if TAITO_GO_CONTAINER_RUNNER sets one.
func containerRunner() string { return os.Getenv("TAITO_GO_CONTAINER_RUNNER") }

// builtinPlugins returns the directory of the built-in plugins of the
// compatibility runtime. Without a runtime it names a directory that does
// not exist: the built-in steps are Go steps, which need no files, so only
// handler files that a runtime adds are then unknown.
func builtinPlugins() string {
	root, err := bridge.FindLegacyRoot()

	if err != nil {
		root = filepath.Join(os.TempDir(), "taito-cli")
	}

	return filepath.Join(root, "legacy", "plugins")
}
