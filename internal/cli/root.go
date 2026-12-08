package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/TaitoUnited/taito-cli/internal/process"
	"github.com/TaitoUnited/taito-cli/internal/project"
)

const rootName = "taito-go"

func init() {
	// List commands and actions in the order they are declared.
	cobra.EnableCommandSorting = false
}

// newRoot builds the native command tree for app.
func newRoot(app *App) *cobra.Command {
	app.targets = map[*cobra.Command]func(project.Effective) []string{}
	root := &cobra.Command{
		Use:           rootName,
		Short:         "Taito Go preview",
		SilenceErrors: true,
		SilenceUsage:  true,
		// Bash owns every command that is not native; see isNative.
		Args: cobra.NoArgs,
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			return app.prepare(cmd)
		},
		CompletionOptions:     cobra.CompletionOptions{DisableDefaultCmd: true},
		DisableFlagsInUseLine: true,
	}
	root.SetIn(app.Stdin)
	root.SetOut(app.Stdout)
	root.SetErr(app.Stderr)
	root.SetFlagErrorFunc(asUsageError)

	flags := root.PersistentFlags()
	flags.StringVarP(&app.env, "env", "e", "", "select a configured environment")
	flags.StringVarP(&app.output, "output", "o", "text", "output format: text or json")
	flags.BoolVarP(&app.plan, "plan", "n", false, "show the commands without running them")
	flags.BoolVarP(&app.verbose, "verbose", "v", false, "print each external command before it runs")
	flags.BoolP("quiet", "q", false, "accepted for compatibility with the Bash CLI")
	_ = flags.MarkHidden("quiet")

	root.AddCommand(
		app.doctorCommand(),
		app.extensionCommand(),
		app.extCommand(),
		container("config", app.configCommands()...),
		app.taskCommand(),
		app.linksCommand(),
		app.openCommand(),
		app.composeCommand(),
		app.cloudRunCommand(),
		app.kubernetesCommand(),
		app.deployCommand(),
		app.environmentCommand(),
		container("terraform", app.terraformCommand()),
		app.helmCommand(),
		app.imageCommand(),
		app.databaseCommand(),
		container("secret", app.secretCommands()...),
		app.randomCommand(),
		app.readmeCommand(),
		app.versionCommand(),
		app.docsCommand(),
	)
	root.SetHelpFunc(func(cmd *cobra.Command, _ []string) {
		if cmd == root {
			_ = writeRootHelp(app.Stdout, root)
			return
		}

		cmd.InitDefaultHelpFlag()
		_ = cmd.UsageFunc()(cmd)
	})
	root.SetUsageTemplate(usageTemplate)

	return root
}

// prepare validates the global options for cmd and configures the runner.
func (app *App) prepare(cmd *cobra.Command) error {
	if app.env != "" && !project.ValidName(app.env) {
		return usageErrorf(cmd, "invalid environment name %q", app.env)
	}

	if app.output != "text" && app.output != "json" {
		return usageErrorf(cmd, "unknown output format %q (use text or json)", app.output)
	}

	if app.plan && cmd.Annotations[annotationPlan] == "" {
		return usageErrorf(cmd, "%s does not support --plan", synopsis(cmd))
	}

	// Plans have a JSON form; other output only where the command says so.
	jsonOutput := cmd.Annotations[annotationJSON] != "" || app.plan && cmd.Annotations[annotationPlan] != ""

	if app.jsonOutput() && !jsonOutput {
		return usageErrorf(cmd, "%s does not support --output json", synopsis(cmd))
	}

	app.Runner = process.Use(app.Runner)

	if app.verbose {
		app.Runner = process.Traced(app.Runner, app.Stderr)
	}

	return nil
}

// isNative reports whether args address a native command. Everything else,
// including bare names such as "config" that also exist in the Bash CLI,
// goes to the Bash launcher.
func isNative(root *cobra.Command, args []string) bool {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return false
	}

	cmd, _, err := root.Find(args)

	if err != nil || cmd == root {
		return false
	}

	return cmd.Annotations[annotationNative] != ""
}

// entries lists every runnable native command in tree order, without the
// hidden ones.
func entries(root *cobra.Command) []*cobra.Command {
	var list []*cobra.Command
	var walk func(*cobra.Command)

	walk = func(cmd *cobra.Command) {
		for _, child := range cmd.Commands() {
			if child.Hidden && child.Annotations[annotationNative] != "" {
				continue
			}

			if child.Annotations[annotationNative] != "" && !child.HasSubCommands() {
				list = append(list, child)
			}

			walk(child)
		}
	}
	walk(root)

	return list
}

func writeRootHelp(out io.Writer, root *cobra.Command) error {
	var help strings.Builder

	help.WriteString("Taito Go preview\n\nUsage: taito-go COMMAND [OPTIONS] [ARG ...]\n\nGo commands\n")

	for _, cmd := range entries(root) {
		fmt.Fprintf(&help, "  %s\n      %s\n", synopsis(cmd), cmd.Short)
	}

	help.WriteString("\nOptions for every Go command\n")
	help.WriteString(root.PersistentFlags().FlagUsages())
	help.WriteString("\nExisting Taito commands are available through the Bash launcher.\n")
	help.WriteString("Run taito-go --legacy-help for the existing command reference.\n")
	_, err := io.WriteString(out, help.String())

	return err
}

const usageTemplate = `Usage: {{.UseLine}}{{if .HasAvailableSubCommands}}

Actions
{{- range .Commands}}{{if .IsAvailableCommand}}
  {{rpad .Name .NamePadding}} {{.Short}}{{end}}{{end}}{{end}}{{if .Long}}

{{.Long}}{{end}}{{if .HasExample}}

Examples
{{.Example}}{{end}}{{if .HasAvailableLocalFlags}}

Options
{{.LocalFlags.FlagUsages | trimTrailingWhitespaces}}{{end}}{{if .HasAvailableInheritedFlags}}

Global options
{{.InheritedFlags.FlagUsages | trimTrailingWhitespaces}}{{end}}
`
