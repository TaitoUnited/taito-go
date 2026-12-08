package cli

import (
	"fmt"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/TaitoUnited/taito-cli/internal/project"
)

func (app *App) doctorCommand() *cobra.Command {
	var strict bool

	return app.command(spec{
		use:   "doctor",
		short: "Check the project configuration and the tools it needs",
		long: "Doctor finds the nearest taito.yaml, checks that it loads, and reports where each tool that the\n" +
			"project needs is installed, such as docker, kubectl, terraform or psql. It does not run the tools\n" +
			"or change anything. With --env it checks the tools of that environment.\n\n" +
			"Doctor exits with status 0 even when tools are missing. With --strict it also checks tool versions\n" +
			"and exits with status 1 when a tool is missing or too old, which suits CI/CD.",
		example: examples(
			"taito doctor",
			"# Check the tools that the dev environment needs",
			"taito doctor --env dev",
			"# Fail when a tool is missing or too old, such as in CI/CD",
			"taito doctor --strict",
			"taito doctor --output json",
		),
		args: cobra.NoArgs,
		json: true,
		flags: func(flags *pflag.FlagSet) {
			flags.BoolVar(&strict, "strict", false, "check tool versions and fail on problems")
		},
		run: func(cmd *cobra.Command, _ []string) error {
			app.cachedPlugins = true
			return app.doctor(cmd.Context(), strict)
		},
	})
}

func (app *App) configCommands() []*cobra.Command {
	var fetch bool
	var migrate migrateOptions

	return []*cobra.Command{
		app.command(spec{
			use:   "validate",
			short: "Validate taito.yaml, every environment and the plugin manifests",
			long: "Validate checks taito.yaml, every environment in it and the manifests of its plugins, and prints\n" +
				"the path of the valid file. Other commands check only the base configuration and the environment\n" +
				"they run in, so run validate after editing taito.yaml and in CI/CD.\n\n" +
				"It also checks that the steps of enabled version 2 plugins name known workflows and anchors.\n" +
				"Remote plugins that are not in the cache get a note on stderr and only their source is checked;\n" +
				"--fetch fetches them first so that their manifests are checked too.",
			example: examples(
				"taito config validate",
				"# Also fetch and check remote plugins that are not cached",
				"taito config validate --fetch",
			),
			args: cobra.NoArgs,
			flags: func(flags *pflag.FlagSet) {
				flags.BoolVar(&fetch, "fetch", false, "fetch remote plugins that are not cached")
			},
			run: func(*cobra.Command, []string) error {
				app.cachedPlugins = !fetch
				file, err := app.load()

				if err != nil {
					return err
				}

				for _, source := range file.Unfetched() {
					if _, err := fmt.Fprintf(app.Stderr, "note: plugin %s is not fetched; its manifest was not checked "+
						"(run 'taito extension fetch' or 'taito config validate --fetch')\n", source.Raw); err != nil {
						return err
					}
				}

				if err := file.Validate(); err != nil {
					return err
				}

				if err := app.validateExtensions(file); err != nil {
					return err
				}

				_, err = fmt.Fprintln(app.Stdout, "Valid configuration:", file.Path)

				return err
			},
		}),
		app.command(spec{
			use:   "explain",
			short: "Show the configuration that commands use in an environment",
			long: "Explain prints the configuration as the selected environment resolves it: the Compose project,\n" +
				"Cloud Run services, Kubernetes targets, Terraform modules, Helm releases, workflows, lifecycle\n" +
				"commands, images and databases. Use it to check what an environment override changes, or what a\n" +
				"target name points to. It changes nothing.",
			example: examples(
				"taito config explain",
				"# Show the configuration as the dev environment overrides it",
				"taito config explain --env dev",
			),
			args: cobra.NoArgs,
			runConfig: func(_ *cobra.Command, _ []string, config project.Effective) error {
				return app.explainConfig(config)
			},
		}),
		app.command(spec{
			use:   "migrate",
			short: "Convert a Taito CLI 1.x taito-config.sh to taito.yaml",
			long: "Migrate runs taito-config.sh with Bash, as Taito CLI 1.x does, once for each environment, and\n" +
				"turns the results into one taito.yaml: the first environment becomes the base configuration and\n" +
				"the others keep only their differences. ~/.taito/taito-config.sh is read first, unless\n" +
				"--no-user-config is given.\n\n" +
				"Databases, Cloud Run services, zone settings and version 2 plugins get their own sections. Credentials,\n" +
				"values that look like secrets, host settings and settings that are empty in every environment are\n" +
				"left out; --verbose lists them.\n\n" +
				"Migrate prints taito.yaml to stdout and a report to stderr. --write writes taito.yaml next to\n" +
				"taito-config.sh instead, and --force lets it replace an existing file. To draft taito.yaml without\n" +
				"running the script, use 'taito config import'.",
			example: examples(
				"# Print taito.yaml and review the report on stderr",
				"taito config migrate",
				"# Migrate only dev and prod, and write taito.yaml",
				"taito config migrate --env dev,prod --write",
				"taito config migrate --file legacy/taito-config.sh --no-user-config",
			),
			args: cobra.NoArgs,
			flags: func(flags *pflag.FlagSet) {
				flags.StringVar(&migrate.file, "file", "", "the taito-config.sh to migrate (default: the nearest one)")
				flags.StringSliceVarP(&migrate.environments, "env", "e", nil, "migrate only these environments (comma-separated)")
				flags.BoolVar(&migrate.write, "write", false, "write taito.yaml instead of printing it")
				flags.BoolVar(&migrate.force, "force", false, "with --write, replace an existing taito.yaml")
				flags.BoolVar(&migrate.alone, "no-user-config", false, "do not source ~/.taito/taito-config.sh first")
			},
			run: func(cmd *cobra.Command, _ []string) error {
				return app.migrateConfig(cmd.Context(), migrate)
			},
		}),
		app.command(spec{
			use:   "import [FILE]",
			short: "Draft taito.yaml from a taito-config.sh without running it",
			long: "Import reads the literal assignments of a Taito CLI 1.x taito-config.sh and prints a draft\n" +
				"taito.yaml to stdout, with diagnostics on stderr; review both before using the draft. It never\n" +
				"runs the script, so it stops at the first command or variable expansion. To evaluate the script\n" +
				"for each environment instead, use 'taito config migrate'.",
			example: examples(
				"taito config import > taito.yaml",
				"taito config import scripts/taito-config.sh",
			),
			args: cobra.MaximumNArgs(1),
			run: func(_ *cobra.Command, args []string) error {
				return app.importConfig(args)
			},
		}),
	}
}

func (app *App) taskCommand() *cobra.Command {
	return app.group("task", "List and run project and plugin tasks",
		app.command(spec{
			use:   "list",
			short: "List project and plugin tasks",
			long: "List prints the tasks of taito.yaml and of the enabled plugins, one per line with its\n" +
				"description. Plugin tasks are named 'PLUGIN.TASK'. With --env it lists the tasks of that\n" +
				"environment, which can differ because environments override tasks and enable plugins.",
			example: examples(
				"taito task list",
				"# List the tasks of the dev environment",
				"taito task list --env dev",
			),
			args: cobra.NoArgs,
			runConfig: func(_ *cobra.Command, _ []string, config project.Effective) error {
				return app.listTasks(config)
			},
		}),
		app.command(spec{
			use:   "run NAME [ARG ...]",
			short: "Run a project or plugin task",
			long: "Run runs a task with the command, working directory and container image that taito.yaml or the\n" +
				"plugin manifest configures. Arguments after NAME are appended to the command. Before the task\n" +
				"starts, taito checks that the variables of secretEnv are set and reads the secrets of secretRefs\n" +
				"from their stores. The exit status is that of the task.",
			example: examples(
				"taito task run greet World",
				"taito task run --env dev greet World",
				"# Show what would run, with its directory and image",
				"taito task run --plan greet World",
			),
			args:        cobra.MinimumNArgs(1),
			passthrough: true,
			plan:        true,
			targets:     taskTargets,
			runConfig: func(cmd *cobra.Command, args []string, config project.Effective) error {
				plan, err := planTask(config, args)

				if err != nil {
					return err
				}

				if app.plan {
					return app.writeTaskPlan(plan)
				}

				return app.execTask(cmd.Context(), plan)
			},
		}),
	)
}
