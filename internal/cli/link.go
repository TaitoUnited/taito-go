package cli

import (
	"fmt"
	"io"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/spf13/cobra"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/ui"
)

func (app *App) linksCommand() *cobra.Command {
	return app.command(spec{
		use:   "links",
		short: "List the links of the project",
		args:  cobra.NoArgs,
		json:  true,
		long: "Links prints the name, URL and description of each link of taito.yaml, as the selected\n" +
			"environment overrides them. Open one with '" + rootName + " open'.",
		example: examples(
			rootName+" links --env dev",
			rootName+" links --env dev --output json",
		),
		runConfig: func(_ *cobra.Command, _ []string, config project.Effective) error {
			links := config.Links

			if links == nil {
				links = map[string]project.Link{}
			}

			app.noteMissingLinks(config, len(links))

			list := linkList{
				SchemaVersion: 1,
				ConfigPath:    config.Path,
				Environment:   config.Environment,
				Links:         links,
			}

			return app.write(list, func(out io.Writer) error {
				if ui.Terminal(out) {
					table := &ui.Table{Tones: []ui.Tone{ui.Accent, ui.Muted}}

					for _, name := range sortedKeys(links) {
						table.Row(
							name,
							ui.Arrow(),
							describe(links[name].URL, links[name].Description),
						)
					}

					return ui.Write(out, table)
				}

				var report strings.Builder

				for _, name := range sortedKeys(links) {
					link := links[name]
					fmt.Fprintf(&report, "%s\t%s", name, link.URL)

					if link.Description != "" {
						fmt.Fprintf(&report, "\t%s", link.Description)
					}

					fmt.Fprintln(&report)
				}

				_, err := io.WriteString(out, report.String())

				return err
			})
		},
	})
}

// linkList is the JSON form of links.
type linkList struct {
	SchemaVersion int                     `json:"schemaVersion"`
	ConfigPath    string                  `json:"configPath"`
	Environment   string                  `json:"environment,omitempty"`
	Links         map[string]project.Link `json:"links"`
}

// noteMissingLinks tells on stderr that links lists nothing: a terminal
// gets a short note and a pipe gets nothing, for scripts.
func (app *App) noteMissingLinks(config project.Effective, count int) {
	if count > 0 {
		return
	}

	if !app.jsonOutput() && ui.Terminal(app.Stdout) {
		writeNote(app.Stderr, ui.Muted, "no links in %s", filepath.Base(config.Path))
	}
}

// describe returns text followed by its muted description, if it has one.
func describe(text, description string) string {
	if description == "" {
		return text
	}

	return text + "  " + ui.Muted.Render(description)
}

func (app *App) openCommand() *cobra.Command {
	return app.command(spec{
		use:   "open LINK",
		short: "Open a link of the project in the browser",
		args:  cobra.ExactArgs(1),
		long: "Open opens the URL of a link of taito.yaml in the default browser, as the selected environment\n" +
			"overrides it.\n\n" +
			"A link with envSuffix: required has no local URL, so it needs --env with another environment.",
		example: examples(
			rootName+" open --env dev app",
			"# Print the browser command instead of running it",
			rootName+" open --env prod --plan admin",
		),
		targets: linkTargets,
		steps: func(_ *cobra.Command, args []string, config project.Effective) ([]process.Command, error) {
			link, err := configuredLink(config, "open", args[0])

			if err != nil {
				return nil, err
			}

			return []process.Command{browserCommand(link.URL)}, nil
		},
	})
}

// browserCommand opens url in the default browser.
func browserCommand(url string) process.Command {
	switch runtime.GOOS {
	case "darwin":
		return process.New("", "open", url)
	case "windows":
		return process.New("", "rundll32", "url.dll,FileProtocolHandler", url)
	default:
		return process.New("", "xdg-open", url)
	}
}

// configuredLink returns the link name of the environment of config, for
// the command that reads it.
func configuredLink(config project.Effective, command, name string) (project.Link, error) {
	link, found := config.Links[name]

	if alias, env, address := strings.Cut(name, ":"); !found && address {
		// The address of Taito CLI (Bash), open NAME:ENV.
		if _, known := config.Links[alias]; known {
			return link, fmt.Errorf(
				"link %q is not configured in %s; select the environment with --env: "+rootName+" %s --env %s %s",
				name,
				config.Path,
				command,
				env,
				alias,
			)
		}
	}

	if !found {
		return link, fmt.Errorf("link %q is not configured in %s", name, config.Path)
	}

	// Taito CLI (Bash) required the environment of such a link, as in
	// open logs:dev, and local has no URL for it.
	if link.EnvSuffix == "required" && config.Environment == project.LocalEnvironment {
		return link, fmt.Errorf(
			"link %s has no local URL; select another environment with --env, as in "+rootName+" %s --env dev %s",
			name,
			command,
			name,
		)
	}

	return link, nil
}
