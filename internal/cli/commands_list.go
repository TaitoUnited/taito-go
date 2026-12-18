package cli

import (
	"io"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/TaitoUnited/taito-go/internal/ui"
)

// commandTree is the JSON form of the commands command.
type commandTree struct {
	SchemaVersion int `json:"schemaVersion"`
	// Program is the name of the command.
	Program string `json:"program"`
	// OptionOrder tells where options go on a command line.
	OptionOrder string `json:"optionOrder"`
	// Effects explains the values of the effect of a command, from the
	// lightest.
	Effects       []commandEffect `json:"effects"`
	GlobalOptions []commandOption `json:"globalOptions"`
	Commands      []commandEntry  `json:"commands"`
}

type commandEffect struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

type commandEntry struct {
	// Command is the command without the name of the program, and Usage
	// its synopsis with the arguments.
	Command string `json:"command"`
	Usage   string `json:"usage"`
	Summary string `json:"summary"`
	// Effect is what the command changes without --plan.
	Effect string `json:"effect"`
	// Plan tells whether the command takes --plan, and then --output json
	// for its plan. JSON tells whether it prints its result as JSON with
	// --output json when it runs.
	Plan bool `json:"plan"`
	JSON bool `json:"json"`
	// NeedsEnv tells that the command always acts on an environment that
	// --env names, and fails without it.
	NeedsEnv bool `json:"needsEnv"`
	// PassesArguments tells that everything after the target goes to the
	// underlying tool, so the options of Taito go before the target.
	PassesArguments bool            `json:"passesArguments"`
	ShortForms      []string        `json:"shortForms,omitempty"`
	Options         []commandOption `json:"options,omitempty"`
	Examples        []string        `json:"examples,omitempty"`
}

type commandOption struct {
	Name        string `json:"name"`
	Shorthand   string `json:"shorthand,omitempty"`
	Type        string `json:"type"`
	Default     string `json:"default,omitempty"`
	Description string `json:"description"`
}

// optionOrderRule is the rule of the command line that agents get wrong.
const optionOrderRule = "Options go after the command words, as in '" + rootName + " links --env dev'. " +
	"The global options may also come first. For a command that passes its arguments on, the " +
	"options go before the target, as in '" + rootName + " task run --env dev NAME ARGS': " +
	"everything after the target goes to the tool."

func commandOptions(flags *pflag.FlagSet) []commandOption {
	var options []commandOption

	flags.VisitAll(func(flag *pflag.Flag) {
		if flag.Hidden || flag.Name == "help" {
			return
		}

		option := commandOption{
			Name: "--" + flag.Name, Type: flag.Value.Type(), Description: flag.Usage,
		}

		if flag.Shorthand != "" {
			option.Shorthand = "-" + flag.Shorthand
		}

		if flag.DefValue != "" && flag.DefValue != "false" && flag.DefValue != "[]" {
			option.Default = flag.DefValue
		}

		options = append(options, option)
	})

	return options
}

// commandEntries describes the commands below root that run something.
func commandEntries(root *cobra.Command) []commandEntry {
	var entries []commandEntry

	for _, cmd := range leafCommands(root) {
		// The commands that build the documentation are not listed. A
		// container, such as secret, is hidden itself and its actions are
		// not.
		if parent := cmd.Parent(); cmd.Hidden ||
			parent.Hidden && parent.Annotations[annotationContainerHelp] == "" {
			continue
		}

		annotations := cmd.Annotations
		entry := commandEntry{
			Command:         commandWords(cmd),
			Usage:           cmd.UseLine(),
			Summary:         cmd.Short,
			Effect:          annotations[annotationEffect],
			Plan:            annotations[annotationPlan] != "",
			JSON:            annotations[annotationJSON] != "",
			NeedsEnv:        annotations[annotationRemote] != "",
			PassesArguments: annotations[annotationForwards] != "",
			Options:         commandOptions(cmd.LocalFlags()),
		}

		for line := range strings.Lines(annotations[annotationShort]) {
			if line = strings.TrimSpace(line); line != "" {
				entry.ShortForms = append(entry.ShortForms, line)
			}
		}

		for line := range strings.Lines(cmd.Example) {
			if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
				entry.Examples = append(entry.Examples, line)
			}
		}

		entries = append(entries, entry)
	}

	return entries
}

func (app *App) commandsCommand() *cobra.Command {
	only := ""

	return app.command(spec{
		use:   "commands",
		short: "List every command with what it changes",
		args:  cobra.NoArgs,
		json:  true,
		flags: func(flags *pflag.FlagSet) {
			flags.StringVar(
				&only,
				"effect",
				"",
				"list only the commands with this effect: read, local, change, destructive or secrets",
			)
		},
		long: "Commands lists every command of " + rootName + " with its effect: what it changes when it runs\n" +
			"without --plan. With --plan every command only reads.\n\n" +
			"A command with the effect 'read' changes nothing. One with 'local' changes only this computer,\n" +
			"whatever --env is: it writes files, builds images or signs in. One with 'change' changes the\n" +
			"environment that it runs for: the containers and databases of this computer without --env,\n" +
			"and a remote environment with --env. One with 'destructive' removes data or resources of that\n" +
			"environment. One with 'secrets' prints or writes secret values.\n\n" +
			"A task has the effect that it declares with 'effect' in taito.yaml, which\n" +
			"'" + rootName + " task list --output json' shows, and counts as a change without one. A command of a\n" +
			"plugin counts as a change.\n\n" +
			"With '--output json' it prints the whole command tree for scripts and AI agents: for each\n" +
			"command its usage, effect, options, examples and aliases, whether it takes --plan and\n" +
			"'--output json', whether it needs --env, and whether it passes its arguments on, with the\n" +
			"global options and the rule for where options go. The tree is that of the program: it has no\n" +
			"tasks or plugin commands of a project.",
		example: examples(
			rootName+" commands",
			rootName+" commands --effect destructive",
			rootName+" commands --output json",
		),
		run: func(cmd *cobra.Command, _ []string) error {
			root := cmd.Root()
			tree := commandTree{
				SchemaVersion: 1, Program: rootName, OptionOrder: optionOrderRule,
				GlobalOptions: commandOptions(root.PersistentFlags()),
			}
			known := false

			for _, effect := range effectDescriptions {
				tree.Effects = append(tree.Effects, commandEffect(effect))
				known = known || effect.Name == only
			}

			if only != "" && !known {
				return usageErrorf(
					cmd,
					"--effect must be read, local, change, destructive or secrets, not %q",
					only,
				)
			}

			for _, entry := range commandEntries(root) {
				if only == "" || entry.Effect == only {
					tree.Commands = append(tree.Commands, entry)
				}
			}

			return app.writeValue(tree, func(out io.Writer) error {
				table := ui.Table{Header: []string{"Command", "Effect", "Summary"}}

				for _, entry := range tree.Commands {
					table.Row(entry.Command, entry.Effect, entry.Summary)
				}

				return ui.Write(out, &table)
			})
		},
	})
}
