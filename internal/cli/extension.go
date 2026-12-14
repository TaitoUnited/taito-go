package cli

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/TaitoUnited/taito-go/internal/bridge"
	"github.com/TaitoUnited/taito-go/internal/extension"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/style"
	"github.com/TaitoUnited/taito-go/pkg/ext"
)

// extensionCommand manages extensions: migrating legacy ones and running
// steps against fixture contexts.
func (app *App) extensionCommand() *cobra.Command {
	var write, update bool
	var contextFile string

	return app.group("extension", "Fetch, migrate and test plugins",
		app.command(spec{
			use:   "fetch",
			short: "Download the remote plugins and extensions of the project",
			long: "Fetch downloads the git and archive plugins of taito.yaml that are not in the plugin cache,\n" +
				"~/.taito/plugins. Commands fetch a missing plugin when they need it; fetch does it ahead of time,\n" +
				"such as in a CI/CD image or before going offline.\n\n" +
				"It also downloads the git and archive extensions of Taito CLI 1.x that taito_extensions and\n" +
				"taito_global_extensions enable, in taito-config.sh, ~/.taito/taito-config.sh and the legacy\n" +
				"section of taito.yaml, into ~/.taito/extensions, where the compatibility runtime finds them: the\n" +
				"default branch of git@HOST:ORG/REPO.git[/FOLDER] into REPO, and the top-level directory NAME of\n" +
				"NAME=https://HOST/PATH.tar.gz. Their specs have no pin, so fetch prints the commit or sha256 that it\n" +
				"got. No other command downloads them. Nothing that fetch downloads runs while it fetches.\n\n" +
				"--update fetches plugins pinned to a branch, tag or abbreviated commit again, which moves them to\n" +
				"the commit that the pin names now. Plugins pinned to a full commit or a sha256 checksum cannot\n" +
				"change and stay as cached. It also downloads the extensions of Taito CLI 1.x again.",
			example: examples(
				rootName+" extension fetch",
				"# Move branch and tag pins to their current commits",
				rootName+" extension fetch --update",
			),
			args: cobra.NoArgs,
			flags: func(flags *pflag.FlagSet) {
				flags.BoolVar(
					&update,
					"update",
					false,
					"fetch plugins pinned to a branch, tag or abbreviated commit, and 1.x extensions, again",
				)
			},
			run: func(cmd *cobra.Command, _ []string) error { return app.fetchPlugins(cmd.Context(), update) },
		}),
		app.command(spec{
			use:   "migrate DIR",
			short: "Draft version 2 manifests for the Taito CLI 1.x plugins of an extension",
			long: "Migrate reads a Taito CLI 1.x extension directory and prints a version 2 taito-plugin.yaml for\n" +
				"each plugin that has handler files, with a list of what it could not convert and needs a person.\n" +
				"--write writes the manifests into the plugin directories and moves the handler files under bin/.\n" +
				"Review the printed drafts before using --write.",
			example: examples(
				"# Review the drafted manifests first",
				rootName+" extension migrate scripts/extension",
				rootName+" extension migrate --write scripts/extension",
			),
			args: cobra.ExactArgs(1),
			flags: func(flags *pflag.FlagSet) {
				flags.BoolVar(&write, "write", false,
					"write the manifests and move the handler files")
			},
			run: func(_ *cobra.Command, args []string) error { return app.migrateExtension(args[0], write) },
		}),
		app.command(spec{
			use:   "run MANIFEST STEP [ARG ...]",
			short: "Run one step of a plugin manifest, to test it",
			long: "Run runs one step, command or hook of a taito-plugin.yaml outside of a workflow, to test a\n" +
				"plugin. It prints the outputs and secrets that the step writes as JSON lines on stdout, and the\n" +
				"output of the step on stderr. The outputs are JSON lines with or without --output json, which\n" +
				"it accepts for scripts that pass it. --context gives a JSON context file,\n" +
				"in the format that steps receive, and arguments after STEP replace its args.\n\n" +
				"The secrets of the secretEnv of the step are added to the context, with their values from the\n" +
				"environment variables of the same names, as in 'DB_PASSWORD=secret " + rootName + " extension run ...'.",
			example: examples(
				rootName+" extension run extensions/vault/taito-plugin.yaml \"vault login\"",
				"# Run the first step against a context fixture; options go before MANIFEST",
				rootName+" extension run --context test/dev-context.json extensions/vault/taito-plugin.yaml steps/0",
				"DB_PASSWORD=secret "+rootName+" extension run extensions/vault/taito-plugin.yaml steps/1",
			),
			args:        cobra.MinimumNArgs(2),
			passthrough: true,
			json:        true,
			flags: func(flags *pflag.FlagSet) {
				flags.StringVar(&contextFile, "context", "",
					"context JSON file (default: an empty context)")
			},
			run: func(cmd *cobra.Command, args []string) error {
				return app.runExtensionStep(cmd, args[0], args[1], contextFile, args[2:])
			},
		}),
	)
}

func (app *App) migrateExtension(directory string, write bool) error {
	plugins, err := extension.Inspect(directory)

	if err != nil {
		return err
	}

	builtins := builtinPlugins()
	builtin := func(command string) []extension.Anchor {
		anchors, _ := bridge.BuiltinAnchors(builtins, command)
		return anchors
	}
	migrated := 0

	for _, plugin := range plugins {
		if !plugin.Legacy() {
			continue
		}

		migrated++
		migration, err := extension.Migrate(plugin, builtin)

		if err != nil {
			return err
		}

		data, err := migration.YAML()

		if err != nil {
			return err
		}

		manifest := filepath.Join(plugin.Directory, extension.ManifestName)

		var report strings.Builder

		fmt.Fprintf(&report, "# %s\n%s", manifest, data)

		for _, note := range migration.Notes {
			fmt.Fprintf(&report, "# TODO %s\n", note)
		}

		if write {
			if err := migration.Apply(); err != nil {
				return err
			}

			fmt.Fprintf(
				&report,
				"# Wrote %s and moved %d handler files under bin/\n",
				manifest,
				len(migration.Moves),
			)
		}

		if _, err := fmt.Fprintln(app.Stdout, report.String()); err != nil {
			return err
		}
	}

	if migrated == 0 {
		_, err = fmt.Fprintf(app.Stdout, "%s has no plugins with handler files\n", directory)
	}

	return err
}

func (app *App) runExtensionStep(
	cmd *cobra.Command,
	manifestPath, item, contextFile string,
	args []string,
) error {
	manifest, err := extension.ReadManifest(manifestPath)

	if err != nil {
		return err
	}

	executable, name, err := manifestItem(manifest, item)

	if err != nil {
		return asUsageError(cmd, err)
	}

	context := ext.Invocation{Extension: manifest.Name, Step: name, Args: []string{}}

	if contextFile != "" {
		loaded, err := ext.LoadContext(contextFile)

		if err != nil {
			return err
		}

		context = *loaded
	}

	if len(args) > 0 {
		context.Args = args
	}

	declareSecrets(&context, executable.SecretEnv)

	command := process.New("", manifest.Resolve(executable.Run)...).With(context.Args...)
	command.Environment = []string{"TAITO_EXTENSION_DIR=" + manifest.Directory}
	outputs, err := extension.Run(
		cmd.Context(),
		app.Runner,
		process.IO{Stdin: app.Stdin, Stdout: app.Stderr, Stderr: app.Stderr},
		extension.Invocation{Command: command, Context: context},
	)

	if err != nil {
		return err
	}

	encoder := json.NewEncoder(app.Stdout)

	for _, output := range outputs {
		if err := encoder.Encode(output); err != nil {
			return err
		}
	}

	return nil
}

// declareSecrets adds the secretEnv secrets of a step to a fixture context
// that does not list them, like taito does for the project secrets. Their
// values come from the environment of taito extension run.
func declareSecrets(context *ext.Invocation, secretEnv []string) {
	for _, entry := range secretEnv {
		variable, name, _ := strings.Cut(entry, "=")
		index := slices.IndexFunc(
			context.Secrets,
			func(secret ext.Secret) bool { return secret.Name == name },
		)

		if index < 0 {
			context.Secrets = append(context.Secrets, ext.Secret{Name: name, Variable: variable})
		} else {
			context.Secrets[index].Variable = cmp.Or(context.Secrets[index].Variable, variable)
		}
	}
}

// manifestItem finds a command, step or hook of a manifest.
func manifestItem(manifest *extension.Manifest, item string) (extension.Executable, string, error) {
	kind, number, numbered := strings.Cut(item, "/")
	index, err := strconv.Atoi(number)

	switch {
	case numbered && err == nil && kind == "steps" && index >= 0 && index < len(manifest.Steps):
		return manifest.Steps[index].Executable, manifest.Steps[index].StepName(), nil
	case numbered && err == nil && kind == "hooks" && index >= 0 && index < len(manifest.Hooks):
		hook := manifest.Hooks[index]

		if len(hook.Service) > 0 {
			return extension.Executable{}, "", errors.New(
				"services run until the command ends; start them directly",
			)
		}

		return hook.Executable, "", nil
	}

	if name, command, ok := manifest.CommandOf(extension.CommandName(item)); ok {
		return command.Executable, name, nil
	}

	for _, step := range manifest.Steps {
		if step.StepName() == item {
			return step.Executable, item, nil
		}
	}

	return extension.Executable{}, "", fmt.Errorf(
		"%s has no command or step %q",
		manifest.Path,
		item,
	)
}

// extCommand is the helper CLI of extension steps: the same prompts and
// output style in every language.
func (app *App) extCommand() *cobra.Command {
	var defaultAnswer string

	return app.group("ext", "Helpers for extension steps",
		app.command(spec{
			use:   "title TEXT",
			short: "Print a step title",
			args:  cobra.ExactArgs(1),
			long: "Title prints TEXT as a heading in the style of the built-in steps, such as at the start of a\n" +
				"step.",
			example: examples(
				rootName + " ext title 'Deploying the database'",
			),
			run: func(_ *cobra.Command, args []string) error {
				_, err := fmt.Fprintf(app.Stdout, "\n%s\n", style.Styled("H1", args[0]))
				return err
			},
		}),
		app.command(spec{
			use:   "note TEXT ...",
			short: "Print a note",
			args:  cobra.MinimumNArgs(1),
			long: "Note prints a highlighted note in the style of the built-in steps. Each TEXT is a line of the\n" +
				"note.",
			example: examples(
				rootName + " ext note 'Remember to rotate the token' 'It expires in 30 days'",
			),
			run: func(_ *cobra.Command, args []string) error {
				_, err := fmt.Fprintf(
					app.Stdout,
					"%s\n",
					style.Styled("NOTE", strings.Join(args, "\n")),
				)

				return err
			},
		}),
		app.command(spec{
			use:   "confirm QUESTION",
			short: "Ask a yes or no question",
			long: "Confirm asks QUESTION on stderr and reads the answer from stdin. It exits with status 0 for yes\n" +
				"and 1 for no. In CI/CD, and for an empty answer or the end of input, the --default answer applies.",
			example: examples(
				rootName+" ext confirm 'Drop the old tables?' || exit 0",
				rootName+" ext confirm --default no 'Delete the backups?'",
			),
			args: cobra.ExactArgs(1),
			flags: func(flags *pflag.FlagSet) {
				flags.StringVar(&defaultAnswer, "default", "yes",
					"answer in CI/CD and for an empty answer: yes or no")
			},
			run: func(cmd *cobra.Command, args []string) error {
				if defaultAnswer != "yes" && defaultAnswer != "no" {
					return usageErrorf(cmd, "--default must be yes or no")
				}

				yes, err := app.ask(cmd, question{text: args[0], yes: defaultAnswer == "yes"})

				if err != nil {
					return err
				}

				if !yes {
					return process.ExitStatus(1)
				}

				return nil
			},
		}),
		app.command(spec{
			use:   "open URL",
			short: "Open a URL in the default browser",
			args:  cobra.ExactArgs(1),
			long: "Open opens URL in the default browser. In CI/CD, where there is no browser, it prints URL\n" +
				"instead.",
			example: examples(
				rootName + " ext open \"https://console.cloud.google.com/run?project=$project\"",
			),
			run: func(cmd *cobra.Command, args []string) error {
				if ciMode() {
					_, err := fmt.Fprintln(app.Stdout, args[0])
					return err
				}

				return app.Runner.Run(
					cmd.Context(),
					browserCommand(args[0]),
					process.IO{Stdout: app.Stdout, Stderr: app.Stderr},
				)
			},
		}),
		app.extSecretCommand(),
		app.extDatabaseCommand(),
		app.extRunOnHostCommand(),
	)
}
