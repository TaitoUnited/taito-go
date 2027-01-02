package cli

import (
	"bytes"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/TaitoUnited/taito-go/internal/cliname"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/ui"
)

// rootName is the command that runs Taito Go, as help and messages show it.
const rootName = cliname.Command

func init() {
	// List commands and actions in the order they are declared.
	cobra.EnableCommandSorting = false

	cobra.AddTemplateFunc("indent", func(text string) string {
		return "  " + strings.ReplaceAll(text, "\n", "\n  ")
	})
}

// newRoot builds the native command tree for app.
func newRoot(app *App) *cobra.Command {
	app.targets = map[*cobra.Command]func(project.Effective) []string{}
	root := &cobra.Command{
		Use:           rootName,
		Short:         "Taito Go",
		SilenceErrors: true,
		SilenceUsage:  true,
		// A word that names no command is refused in run; see isNative.
		Args: cobra.NoArgs,
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			return app.prepare(cmd, args)
		},
		PersistentPostRun:     func(cmd *cobra.Command, args []string) { app.notePlan(cmd, args) },
		CompletionOptions:     cobra.CompletionOptions{DisableDefaultCmd: true},
		DisableFlagsInUseLine: true,
	}
	root.SetIn(app.Stdin)
	root.SetOut(app.Stdout)
	root.SetErr(app.Stderr)
	root.SetFlagErrorFunc(asUsageError)

	flags := root.PersistentFlags()
	flags.VarP(
		&onceValue{target: &app.env, option: "--env"}, "env", "e",
		"select a configured environment; without it, local",
	)
	flags.StringVarP(&app.output, "output", "o", "text", "output format: text or json")
	flags.BoolVarP(&app.plan, "plan", "n", false, "show the commands without running them")
	flags.BoolVarP(&app.verbose, "verbose", "v", false,
		"print each external command before it runs")
	flags.BoolVar(&app.timed, "timings", false,
		"print how long each external program took, when the command ends")
	flags.StringVarP(&app.worktree, "worktree", "w", "",
		"run the command in a git worktree of the repository, by name; main is the main checkout")
	flags.BoolP("quiet", "q", false, "accepted for compatibility with the Bash CLI")
	_ = flags.MarkHidden("quiet")

	// The order is the order of the help and of the reference: what a
	// developer runs every day first, then deployment, then the commands
	// about the configuration and for the authors of plugins.
	root.AddCommand(
		app.composeCommand(),
		app.databaseCommand(),
		app.taskCommand(),
		app.linksCommand(),
		app.openCommand(),
		app.waitCommand(),
		app.kubernetesCommand(),
		app.cloudRunCommand(),
		app.deployCommand(),
		app.environmentCommand(),
		app.authCommand(),
		app.promoteCommand(),
		app.imageCommand(),
		app.helmCommand(),
		container(
			"terraform",
			"Plan or apply a configured Terraform module",
			app.terraformCommand(),
		),
		container(
			"pulumi",
			"Preview, update or read a configured Pulumi program",
			app.pulumiCommand(),
		),
		container(
			"secret",
			"Read and write the secrets of taito.yaml",
			app.secretCommands()...),
		container(
			"zone",
			"Apply, check and destroy the shared infrastructure of a zone",
			app.zoneCommands()...),
		container(
			"config",
			"Validate, explain and migrate taito.yaml",
			app.configCommands()...),
		app.doctorCommand(),
		app.extensionCommand(),
		app.extCommand(),
		app.randomCommand(),
		app.agentCommand(),
		app.approveCommand(),
		app.commandsCommand(),
		app.versionCommand(),
		app.upgradeCommand(),
		app.docsCommand(),
	)
	root.SetHelpFunc(func(cmd *cobra.Command, _ []string) {
		if cmd == root {
			_ = writeRootHelp(app.Stdout, root)
			return
		}

		// The usage is written as it always was, and styled on its way
		// to a terminal.
		var usage bytes.Buffer

		cmd.InitDefaultHelpFlag()
		cmd.SetOut(&usage)
		cmd.SetErr(&usage)

		restore := hideUnsupported(root, cmd)
		_ = cmd.UsageFunc()(cmd)

		restore()
		cmd.SetOut(nil)
		cmd.SetErr(nil)

		_ = ui.Write(app.Stdout, ui.Help(usage.String()))
	})
	root.SetUsageTemplate(usageTemplate)

	markWorkflowCommands(root)
	markShortForms(root)
	markEffects(root)

	return root
}

// prepare validates the global options for cmd and configures the runner.
// An unknown action of a group is reported first, as the options are not
// what is wrong then.
func (app *App) prepare(cmd *cobra.Command, args []string) error {
	if isGroup(cmd) && len(args) > 0 {
		return unknownAction(cmd, args[0])
	}

	app.noteLongForm()

	if err := app.checkWorktree(); err != nil {
		return err
	}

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
	jsonOutput := cmd.Annotations[annotationJSON] != "" ||
		app.plan && cmd.Annotations[annotationPlan] != ""

	if app.jsonOutput() && !jsonOutput {
		return usageErrorf(cmd, "%s does not support --output json", synopsis(cmd))
	}

	// A command that names no environment runs in local, and never
	// reaches a remote one.
	// A taito option among the arguments that a command passes on, such
	// as --env after the target, is reported as misplaced first.
	if cmd.Annotations[annotationRemote] != "" && app.env == "" {
		if cmd.Annotations[annotationForwards] != "" {
			if err := app.checkPassedOptions(cmd, args); err != nil {
				return err
			}
		}

		return app.needsEnvironment(cmd, args)
	}

	// The help of a task or a migration runs nothing.
	if !app.checkOnly && app.asksHelp(cmd, args) {
		return nil
	}

	app.records = !app.plan && cmd.Annotations[annotationEffect] != effectRead
	app.rawRunner = app.Runner

	if err := app.checkAgent(cmd, args); err != nil {
		return err
	}

	app.Runner = process.Use(app.Runner)

	if app.verbose {
		app.Runner = process.Traced(app.Runner, app.Stderr)
	}

	app.timeRunner(cmd)

	return app.selectTools()
}

// hideUnsupported hides --plan and --output from the help of cmd when it
// does not support them, and returns the function that shows them again.
func hideUnsupported(root, cmd *cobra.Command) func() {
	flags := root.PersistentFlags()
	plan, output := flags.Lookup("plan"), flags.Lookup("output")
	hidden := []bool{plan.Hidden, output.Hidden}

	plan.Hidden = plan.Hidden || cmd.Annotations[annotationPlan] == ""
	output.Hidden = output.Hidden ||
		cmd.Annotations[annotationPlan] == "" && cmd.Annotations[annotationJSON] == ""

	return func() { plan.Hidden, output.Hidden = hidden[0], hidden[1] }
}

// isNative reports whether args address a native command, after any global
// options that precede the command words. Everything else is a short form,
// a task or an unknown command.
func isNative(root *cobra.Command, args []string) bool {
	args = withoutGlobals(root, args)

	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return false
	}

	cmd, rest, err := root.Find(args)

	if err != nil || cmd == root {
		return false
	}

	if cmd.Annotations[annotationNative] != "" {
		return true
	}

	return showsContainerHelp(cmd, rest)
}

// withoutGlobals removes the global options, with their values, from the
// start of args. It stops at the first word that is not a global option, so
// options of the Bash launcher are kept.
func withoutGlobals(root *cobra.Command, args []string) []string {
	flags := root.PersistentFlags()

	for len(args) > 0 {
		name, _, hasValue := strings.Cut(args[0], "=")

		var flag *pflag.Flag

		switch {
		case strings.HasPrefix(name, "--") && len(name) > 2:
			flag = flags.Lookup(name[2:])
		case strings.HasPrefix(name, "-") && len(name) > 1:
			flag, hasValue = globalShorthands(flags, args[0][1:])
		}

		if flag == nil {
			return args
		}

		args = args[1:]

		// An option that takes a value has it in the next word.
		if !hasValue && flag.NoOptDefVal == "" {
			if len(args) == 0 {
				return nil
			}

			args = args[1:]
		}
	}

	return args
}

// globalShorthands reads combined shorthands, such as -nv or -ve dev or
// -edev, the way pflag does. It returns the last flag, with hasValue true
// when the word itself holds its value, or nil when a shorthand is not a
// global option.
func globalShorthands(flags *pflag.FlagSet, shorthands string) (flag *pflag.Flag, hasValue bool) {
	for index := range len(shorthands) {
		flag = flags.ShorthandLookup(shorthands[index : index+1])

		if flag == nil {
			return nil, false
		}

		// An option that takes a value has the rest of the word as it; a
		// bool option may have one after "=", such as -n=false.
		if flag.NoOptDefVal == "" || strings.HasPrefix(shorthands[index+1:], "=") {
			return flag, index+1 < len(shorthands)
		}
	}

	return flag, false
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

	help.WriteString("Usage: " + rootName + " COMMAND [OPTIONS] [ARG ...]\n\nCommands\n")

	for _, cmd := range entries(root) {
		fmt.Fprintf(&help, "  %s\n      %s\n", synopsis(cmd), cmd.Short)
	}

	help.WriteString("\n" + shortHelp(root))
	help.WriteString("\nOptions for every command\n")
	help.WriteString(root.PersistentFlags().FlagUsages())

	return ui.Write(
		out,
		ui.Banner{Word: brandWord, Plain: brandName},
		ui.Text(""),
		ui.Help(help.String()),
	)
}

// brandName is the name of the program, and brandWord what its banner
// spells in a terminal.
const (
	brandName = "Taito Go"
	brandWord = "taito go"
)

const usageTemplate = `Usage: {{.UseLine}}{{if .HasAvailableSubCommands}}

Actions
{{- range .Commands}}{{if .IsAvailableCommand}}
  {{rpad .Name .NamePadding}} {{.Short}}{{end}}{{end}}{{end}}{{if .Long}}

{{.Long}}{{end}}{{if .HasExample}}

Examples
{{.Example}}{{end}}{{with index .Annotations "taito/short"}}

Alias
{{indent .}}{{end}}{{if .HasAvailableLocalFlags}}

Options
{{.LocalFlags.FlagUsages | trimTrailingWhitespaces}}{{end}}{{if .HasAvailableInheritedFlags}}

Global options
{{.InheritedFlags.FlagUsages | trimTrailingWhitespaces}}{{end}}
`

// onceValue is a string option that may be given once. A second, different
// value is refused instead of replacing the first: a command must not run
// in another environment than the one that the reader sees first.
type onceValue struct {
	target *string
	option string
	set    bool
}

func (value *onceValue) String() string {
	if value.target == nil {
		return ""
	}

	return *value.target
}

func (value *onceValue) Type() string { return "string" }

func (value *onceValue) Set(text string) error {
	if value.set && *value.target != text {
		return fmt.Errorf(
			"%s is given twice, with %q and %q; select one",
			value.option, *value.target, text,
		)
	}

	*value.target, value.set = text, true

	return nil
}
