package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/TaitoUnited/taito-go/internal/bridge"
	"github.com/TaitoUnited/taito-go/internal/project"
)

func (app *App) readmeCommand() *cobra.Command {
	return app.command(spec{
		use: "readme", short: "Print the project README", args: cobra.NoArgs,
		long: "Readme prints the README.md of the project: the one in the nearest directory, from the working\n" +
			"directory up, that has a taito.yaml or taito-config.sh.",
		example: examples(
			"taito readme",
			"taito readme | less",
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
		use: "version", short: "Print the version of Taito CLI", args: cobra.NoArgs, json: true,
		long: "Version prints the release version of Taito CLI. --notes prints the release notes instead.\n" +
			"With --output json it prints an object with 'version' and, when known, the 'revision' that the\n" +
			"binary was built from.",
		example: examples(
			"taito version",
			"taito version --output json",
			"taito version --notes",
		),
		flags: func(flags *pflag.FlagSet) {
			flags.BoolVar(&notes, "notes", false, "show the release changelog")
		},
		run: func(cmd *cobra.Command, _ []string) error {
			data, err := releaseNotes()

			if notes && app.jsonOutput() {
				return usageErrorf(cmd, "--notes does not support --output json")
			}

			if notes {
				if err != nil {
					return fmt.Errorf("find release notes: %w", err)
				}

				_, err = app.Stdout.Write(data)

				return err
			}

			version := runtimeVersion

			if err == nil {
				for line := range strings.Lines(string(data)) {
					title, isHeading := strings.CutPrefix(line, "## ")

					if isHeading && title != "" && title[0] >= '0' && title[0] <= '9' {
						version = strings.TrimSpace(title)
						break
					}
				}
			}

			report := struct {
				SchemaVersion int    `json:"schemaVersion"`
				Version       string `json:"version"`
				Revision      string `json:"revision,omitempty"`
			}{1, version, revision()}

			return app.write(report, func(out io.Writer) error {
				_, err := fmt.Fprintln(out, version)

				return err
			})
		},
	})
}

func releaseNotes() ([]byte, error) {
	root, err := checkoutRoot()

	if err != nil {
		return nil, err
	}

	return os.ReadFile(filepath.Join(root, "CHANGELOG.md"))
}

// containerRunner returns the launcher that runs Bash commands in the tools
// container, if TAITO_GO_CONTAINER_RUNNER sets one.
func containerRunner() string { return os.Getenv("TAITO_GO_CONTAINER_RUNNER") }

// checkoutRoot returns the taito-cli checkout: the one that holds the
// container launcher at legacy/src/taito, or the one found on the host.
func checkoutRoot() (string, error) {
	if runner := containerRunner(); runner != "" {
		return filepath.Dir(filepath.Dir(filepath.Dir(runner))), nil
	}

	return bridge.FindLegacyRoot()
}
