package cli

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/TaitoUnited/taito-go/internal/project"
)

// The shell completion scripts in support/ call "taito-go autocomplete
// PREFIX" (or "descriptions PREFIX"). Each output line is a full command
// line; the scripts pick the word at the cursor. Native suggestions are
// generated from the command tree, and Bash appends the legacy commands.

func discovery(args []string) (mode string, prefix []string, found bool) {
	args = withoutQuiet(args)

	if len(args) != 0 && (args[0] == "autocomplete" || args[0] == "descriptions") {
		return args[0], args[1:], true
	}

	return "", nil, false
}

func withoutQuiet(args []string) []string {
	for len(args) > 0 && (args[0] == "-q" || args[0] == "--quiet") {
		args = args[1:]
	}

	return args
}

// writeNativeSuggestions lists the synopsis of every native command that
// starts with prefix.
func writeNativeSuggestions(
	out io.Writer,
	root *cobra.Command,
	mode string,
	prefix []string,
) error {
	filter := strings.Join(prefix, " ")

	for _, cmd := range entries(root) {
		line := synopsis(cmd)

		if !strings.HasPrefix(line, filter) {
			continue
		}

		if err := writeSuggestion(out, mode, line, cmd.Short); err != nil {
			return err
		}
	}

	return nil
}

func writeSuggestion(out io.Writer, mode, line, description string) error {
	if mode == "descriptions" {
		_, err := fmt.Fprintf(out, "%-40s # %s\n", line, description)
		return err
	}

	_, err := fmt.Fprintln(out, line)

	return err
}

// writeProjectSuggestions completes actions, environments and configured
// targets for a native command. It reports false when prefix does not
// address a native command.
func (app *App) writeProjectSuggestions(
	root *cobra.Command,
	mode string,
	prefix []string,
) (bool, error) {
	words := strings.Fields(strings.Join(prefix, " "))

	if len(words) == 0 {
		return false, nil
	}

	if !isNative(root, words) {
		return false, nil
	}

	cmd, rest, _ := root.Find(words)
	path := strings.Fields(strings.TrimPrefix(cmd.CommandPath(), rootName))
	words = slices.Concat(path, rest)
	consumed := len(path)

	if cmd.HasSubCommands() {
		action := ""

		if len(rest) > 0 {
			action = rest[len(rest)-1]
		}

		if len(rest) > 1 {
			return true, nil
		}

		var names []string

		for _, child := range cmd.Commands() {
			if child.IsAvailableCommand() {
				names = append(names, child.Name())
			}
		}

		return true, completeWords(app.Stdout, mode, path, action, names, "Action")
	}

	targets := app.targets[cmd]

	if targets == nil {
		targets = func(project.Effective) []string { return nil }
	}

	// Completion does not fetch plugins.
	app.cachedPlugins = true
	file, err := app.load()

	if err != nil || cmd.DisableFlagParsing {
		return true, nil //nolint:nilerr // without a valid project there is nothing to complete
	}

	// A pattern offers its prefix, such as pr- for pr-*, for the user to
	// finish.
	environments := file.Environments()

	for _, pattern := range file.Patterns() {
		environments = append(environments, strings.TrimSuffix(pattern, "*"))
	}

	environment, target := "", ""

	for index := consumed; index < len(words); index++ {
		word := words[index]

		if !strings.HasPrefix(word, "-") || word == "-" {
			if index < len(words)-1 {
				return true, nil
			}

			target = word

			continue
		}

		flag, head, value, inline := option(cmd, word)

		if flag == nil || flag.NoOptDefVal != "" {
			continue
		}

		isEnv := flag.Name == "env"

		switch {
		case inline:
			if isEnv && !file.Defines(value) {
				return true, completeWords(
					app.Stdout,
					mode,
					words[:index],
					word,
					prefixed(head, environments),
					"Environment",
				)
			}
		case index == len(words)-1:
			if isEnv {
				return true, completeWords(app.Stdout, mode, words, "", environments, "Environment")
			}

			return true, nil
		default:
			index++
			value = words[index]

			if isEnv && !file.Defines(value) {
				return true, completeWords(
					app.Stdout,
					mode,
					words[:index],
					value,
					environments,
					"Environment",
				)
			}
		}

		if isEnv {
			environment = value
		}
	}

	config, err := file.Resolve(environment)

	if err != nil {
		return true, nil //nolint:nilerr // an unresolvable environment offers no completions
	}

	if environment == "" && target == "" {
		if err := completeWords(
			app.Stdout,
			mode,
			words,
			"",
			prefixed("--env=", environments),
			"Environment",
		); err != nil {
			return true, err
		}
	}

	if target != "" {
		words = words[:len(words)-1]
	}

	return true, completeWords(app.Stdout, mode, words, target, targets(config), "Target")
}

// option finds the flag of cmd that word sets. head is the part of word
// before an inline value, as in "--env=" or "-e"; inline reports whether
// word holds the value. Combined short options are read the way pflag
// reads them: the first one that takes a value takes the rest of the word.
func option(cmd *cobra.Command, word string) (flag *pflag.Flag, head, value string, inline bool) {
	if name, ok := strings.CutPrefix(word, "--"); ok {
		name, value, inline = strings.Cut(name, "=")

		if flag = cmd.Flag(name); flag != nil && inline {
			head = "--" + name + "="
		}

		return flag, head, value, inline
	}

	shorthands := word[1:]

	for index := range len(shorthands) {
		flag = cmd.Flags().ShorthandLookup(shorthands[index : index+1])

		if flag == nil {
			flag = cmd.InheritedFlags().ShorthandLookup(shorthands[index : index+1])
		}

		if flag == nil || flag.NoOptDefVal != "" {
			continue
		}

		head, rest := word[:index+2], shorthands[index+1:]

		if rest == "" {
			return flag, "", "", false
		}

		if value, found := strings.CutPrefix(rest, "="); found {
			return flag, head + "=", value, true
		}

		return flag, head, rest, true
	}

	return nil, "", "", false
}

func completeWords(
	out io.Writer,
	mode string,
	base []string,
	prefix string,
	choices []string,
	description string,
) error {
	command := strings.Join(base, " ")

	for _, choice := range choices {
		if strings.HasPrefix(choice, prefix) {
			if err := writeSuggestion(out, mode, command+" "+choice, description); err != nil {
				return err
			}
		}
	}

	return nil
}

// prefixed returns each choice with prefix in front, such as "--env=dev".
func prefixed(prefix string, choices []string) []string {
	options := make([]string, len(choices))

	for index, choice := range choices {
		options[index] = prefix + choice
	}

	return options
}

// sortedKeys lists the keys of entries in order.
func sortedKeys[V any](entries map[string]V) []string {
	return slices.Sorted(maps.Keys(entries))
}

// targetsOf completes the names of the entries that section selects from
// the configuration.
func targetsOf[V any](
	section func(project.Effective) map[string]V,
) func(project.Effective) []string {
	return targetsWhere(section, nil)
}

// targetsWhere completes the names of the entries that section selects and
// keep accepts. A nil keep accepts every entry.
func targetsWhere[V any](
	section func(project.Effective) map[string]V,
	keep func(V) bool,
) func(project.Effective) []string {
	return func(config project.Effective) []string {
		entries := section(config)

		var names []string

		for _, name := range sortedKeys(entries) {
			if keep == nil || keep(entries[name]) {
				names = append(names, name)
			}
		}

		return names
	}
}

// Completion candidates of the configured targets.
var (
	databaseTargets = targetsOf(
		func(config project.Effective) map[string]project.Database { return config.Databases },
	)
	secretTargets = targetsOf(
		func(config project.Effective) map[string]project.Secret { return config.Secrets },
	)
	taskTargets = targetsOf(
		func(config project.Effective) map[string]project.ResolvedTask {
			tasks := maps.Clone(config.Tasks)

			maps.DeleteFunc(tasks, func(_ string, task project.ResolvedTask) bool {
				return task.Internal
			})

			return tasks
		},
	)
	imageTargets = targetsOf(
		func(config project.Effective) map[string]project.Image { return config.Images },
	)
	linkTargets = targetsOf(
		func(config project.Effective) map[string]project.Link { return config.Links },
	)
	workflowTargets = targetsOf(func(config project.Effective) map[string][]project.DeploymentStep {
		return config.Deployments.Workflows
	})
	terraformTargets = targetsOf(func(config project.Effective) map[string]project.TerraformModule {
		return config.Deployments.Terraform
	})
	pulumiTargets = targetsOf(func(config project.Effective) map[string]project.PulumiProgram {
		return config.Deployments.Pulumi
	})
	helmTargets = targetsOf(
		func(config project.Effective) map[string]project.HelmRelease { return config.Deployments.Helm },
	)
	composeTargets = targetsOf(func(config project.Effective) map[string]string {
		if config.Compose == nil {
			return nil
		}

		return config.Compose.Targets
	})
	cloudRunTargets = targetsOf(func(config project.Effective) map[string]string {
		if config.CloudRun == nil {
			return nil
		}

		return config.CloudRun.Targets
	})
	kubernetesTargets = targetsOf(
		func(config project.Effective) map[string]project.KubernetesTarget {
			if config.Kubernetes == nil {
				return nil
			}

			return config.Kubernetes.Targets
		},
	)
)
