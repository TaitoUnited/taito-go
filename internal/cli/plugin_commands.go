package cli

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/TaitoUnited/taito-go/internal/plugins"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/shortform"
)

// reservedCommand reports whether the first word of a plugin command is
// taken by Taito: a Go command, a command group of the Go commands and of
// Taito CLI 1.x, such as secret, or a short form. Built-in commands
// win, so such a plugin command is refused.
func reservedCommand(root *cobra.Command, name string) bool {
	first, _, _ := strings.Cut(name, " ")

	if slices.Contains(shortTasks, first) || slices.ContainsFunc(
		shortform.Forms,
		func(form shortform.Form) bool { return form.Words()[0] == first },
	) {
		return true
	}

	return slices.ContainsFunc(
		root.Commands(),
		func(cmd *cobra.Command) bool { return cmd.Name() == first },
	) ||
		slices.Contains([]string{"help", "auth", "open"}, first)
}

// pluginCommandClashes lists the commands of plugins that a built-in
// command takes, for config validate.
func pluginCommandClashes(root *cobra.Command, loaded []plugins.Plugin) []error {
	var problems []error

	for _, plugin := range loaded {
		for _, name := range slices.Sorted(maps.Keys(plugin.Manifest.Commands)) {
			if reservedCommand(root, name) {
				first, _, _ := strings.Cut(name, " ")
				problems = append(
					problems,
					fmt.Errorf(
						"%s: command %q: %q is a built-in command of taito, which wins; rename the command",
						plugin.Manifest.Path,
						name,
						first,
					),
				)
			}
		}
	}

	return problems
}

// pluginCommand adds the command of a plugin of taito.yaml that args name
// to root, and reports whether it did. A command of the address form of
// Taito CLI 1.x, such as vault login:dev, is left to the compatibility
// runtime, which runs plugin commands too.
func (app *App) pluginCommand(root *cobra.Command, args []string) bool {
	words := withoutGlobals(root, args)

	if len(words) == 0 || strings.HasPrefix(words[0], "-") ||
		slices.ContainsFunc(words, func(word string) bool {
			return strings.Contains(word, ":")
		}) {
		return false
	}

	file, err := app.load()

	if err != nil {
		return false
	}

	env, _ := globalEnvironment(root, args[:len(args)-len(words)])
	config, err := file.Resolve(env)

	if err != nil {
		return false
	}

	loaded, err := plugins.Load(config)

	if err != nil {
		return false
	}

	item, size, found := plugins.Command(loaded, words)

	if !found || reservedCommand(root, item.Name) {
		return false
	}

	app.addPluginCommand(
		root,
		strings.Fields(item.Name)[:size],
		item.Executable.Run,
		pluginCommandShort(item),
	)

	return true
}

func pluginCommandShort(item plugins.Item) string {
	if description := item.Plugin.Manifest.Commands[item.Name].Description; description != "" {
		return strings.TrimSuffix(description, ".")
	}

	return "Run the command of plugin " + item.Plugin.Name()
}

// addPluginCommand adds the command of words to root, under groups for
// the words before the last.
func (app *App) addPluginCommand(root *cobra.Command, words, line []string, short string) {
	parent := root

	for _, word := range words[:len(words)-1] {
		group := &cobra.Command{
			Use:         word + " ACTION",
			Short:       "Commands of plugins",
			Annotations: map[string]string{annotationNative: "true"},
		}
		parent.AddCommand(group)
		parent = group
	}

	name := strings.Join(words, " ")
	cmd := app.command(spec{
		use:   words[len(words)-1] + " [ARG ...]",
		short: short,
		long: short + ".\n\nA command of a plugin of taito.yaml. It runs " + process.QuoteArgs(
			line,
		) + " in the project root,\n" +
			"with the arguments of the command after those of the manifest and the step context in TAITO_CONTEXT.",
		args:        cobra.ArbitraryArgs,
		passthrough: true,
		plan:        true,
		runConfig: func(cmd *cobra.Command, _ []string, config project.Effective) error {
			loaded, err := plugins.Load(config)

			if err != nil {
				return err
			}

			item, size, found := plugins.Command(loaded, strings.Fields(name))

			if !found || size != len(words) {
				return fmt.Errorf(
					"no plugin of %s has the command %q in %s",
					config.Path,
					name,
					config.Environment,
				)
			}

			session := app.hooks.session

			if app.plan {
				command, err := session.PlanCommand(item)

				if err != nil {
					return err
				}

				plan := newProcessPlan(config, app.planToolsImage(nil), []process.Command{command})
				plan.Plugins = []planPlugin{app.planPlugin(cmd.Context(), session, 0, item)}

				return app.writePlan(plan)
			}

			// The command runs with the runner of the session, so the
			// before hooks start here.
			if err := app.hooks.begin(cmd.Context(), app.Stderr); err != nil {
				return err
			}

			return session.Run(cmd.Context(), item)
		},
	})
	parent.AddCommand(cmd)
}
