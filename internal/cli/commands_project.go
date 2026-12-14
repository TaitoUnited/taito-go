package cli

import (
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/TaitoUnited/taito-go/internal/project"
)

func (app *App) doctorCommand() *cobra.Command {
	var strict bool

	return app.command(spec{
		use:   "doctor",
		short: "Check the project configuration and the tools it needs",
		long: "Doctor finds the nearest taito.yaml, checks that it loads, and reports where each tool that the\n" +
			"project needs is installed, such as docker, kubectl, terraform or psql. It changes nothing. It runs\n" +
			"the tools only for their versions, with --strict. In container mode it checks that Docker has the\n" +
			"tools image, which it never pulls, and if so starts short-lived containers of it to check which\n" +
			"tools the image has and how they reach the ports of this computer. With --env it checks the tools\n" +
			"of that environment.\n\n" +
			"For a missing tool it tells how to install it. It also lists the tools of tools.versions in\n" +
			"taito.yaml, with the version that the project requires.\n\n" +
			"Doctor exits with status 0 even when tools are missing. With --strict it also checks tool versions\n" +
			"and exits with status 1 when a tool is missing, too old or not the version that the project\n" +
			"requires, which suits CI/CD.",
		example: examples(
			rootName+" doctor",
			"# Check the tools that the dev environment needs",
			rootName+" doctor --env dev",
			"# Fail when a tool is missing or too old, such as in CI/CD",
			rootName+" doctor --strict",
			rootName+" doctor --output json",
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
	var defaultsFile string
	var migrate migrateOptions

	return []*cobra.Command{
		app.command(spec{
			use:   "validate",
			short: "Validate taito.yaml, every environment and the plugin manifests",
			long: "Validate checks taito.yaml, every environment in it and the manifests of its plugins, and prints\n" +
				"the path of the valid file. Other commands check only the base configuration and the environment\n" +
				"they run in, local without --env, so run validate after editing taito.yaml and in CI/CD.\n\n" +
				"It also checks that the steps of enabled version 2 plugins name known workflows and anchors.\n" +
				"Remote plugins that are not in the cache get a note on stderr and only their source is checked;\n" +
				"--fetch fetches them first so that their manifests are checked too.\n\n" +
				"It validates taito.yaml as merged with its defaults: ~/.taito/defaults.yaml, the organization\n" +
				"defaults that the defaults section names and, for local, taito.user.yaml, and lists the files.\n" +
				"With --defaults it checks one defaults file alone instead, outside a project: its keys, types\n" +
				"and variables.\n\n" +
				"With --output json it prints an object with 'valid', 'configPath', 'defaults' and, for an invalid\n" +
				"configuration, 'error', and exits with status 1 when the configuration is invalid.",
			example: examples(
				rootName+" config validate",
				"# Machine-readable result, such as for CI/CD and agents",
				rootName+" config validate --output json",
				"# Also fetch and check remote plugins that are not cached",
				rootName+" config validate --fetch",
				"# Check a defaults file by itself",
				rootName+" config validate --defaults ~/.taito/defaults.yaml",
			),
			args: cobra.NoArgs,
			json: true,
			flags: func(flags *pflag.FlagSet) {
				flags.BoolVar(&fetch, "fetch", false, "fetch remote plugins that are not cached")
				flags.StringVar(&defaultsFile, "defaults", "",
					"check this defaults file alone instead of the project")
			},
			run: func(*cobra.Command, []string) error {
				if defaultsFile != "" {
					return app.validateDefaults(defaultsFile)
				}

				return app.validateConfig(fetch)
			},
		}),
		app.command(spec{
			use:   "explain",
			short: "Show the configuration that commands use in an environment",
			long: "Explain prints the configuration as the selected environment resolves it: the Compose project,\n" +
				"Cloud Run services, Kubernetes targets, Terraform modules, Helm releases, workflows, lifecycle\n" +
				"commands, images and databases. Use it to check what an environment override changes, or what a\n" +
				"target name points to. It changes nothing.\n\n" +
				"It prints each variable of the environment with the place that set it, and the TAITO_* values\n" +
				"that Taito provides to Compose files, tasks, plugins, Terraform modules and rendered values\n" +
				"files. Their values are printed, so keep credentials under secrets.\n\n" +
				"It also lists the files merged with taito.yaml, from ~/.taito/defaults.yaml to taito.user.yaml,\n" +
				"and the settings that each one set.\n\n" +
				"With --output json it prints the resolved sections under 'config', with the field names of\n" +
				"taito.yaml, the files under 'layers' and the file of each setting that a defaults file set under\n" +
				"'origins'. The plugins, legacy and zone sections are left out. Each variable is under\n" +
				"'variables' with its value and source, and the values of Taito are under 'taitoValues'.",
			example: examples(
				rootName+" config explain",
				rootName+" config explain --env dev --output json",
				"# Show the configuration as the dev environment overrides it",
				rootName+" config explain --env dev",
			),
			args: cobra.NoArgs,
			json: true,
			runConfig: func(_ *cobra.Command, _ []string, config project.Effective) error {
				if app.jsonOutput() {
					return app.explainConfigJSON(config)
				}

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
				"Databases, with the Cloud SQL proxies that the gcp plugin starts, Cloud Run services, zone settings\n" +
				"and version 2 plugins get their own sections, and local gets the docker-compose.yaml and services\n" +
				"that the docker-compose plugin ran. Credentials, values that look like secrets, host\n" +
				"settings and settings that are empty in every environment are left out; --verbose lists them.\n" +
				"With --verbose and TAITO_DEBUG=1 it also prints the commands that evaluate taito-config.sh.\n\n" +
				"Environments that taito-config.sh sets up by name, such as pr-123 for pull requests, become\n" +
				"patterns, such as pr-*, when the migration finds the logic and taito.yaml reproduces what\n" +
				"taito-config.sh exports for two sample names; the report lists the rest. Patterns that only\n" +
				"the generic files of the 1.x project template set up, as environments of their own, such as\n" +
				"the f-* and h-* branch environments of full-stack-template, are left out unless\n" +
				"--include-template-patterns is given.\n\n" +
				"Migrate prints taito.yaml to stdout and a report to stderr. --write writes taito.yaml next to\n" +
				"taito-config.sh instead. It refuses to replace an existing file without --force, and to write\n" +
				"one that loses environments set up by name, which it could not convert, without\n" +
				"--accept-lost-environments. To draft taito.yaml without running the script, use\n" +
				"'" + rootName + " config import'.\n\n" +
				"With --user-defaults it runs ~/.taito/taito-config.sh instead and drafts ~/.taito/defaults.yaml,\n" +
				"the user defaults of the Go version, listing what becomes of each setting; --write writes it.\n" +
				"Without --user-defaults it never writes outside the project.",
			example: examples(
				"# Print taito.yaml and review the report on stderr",
				rootName+" config migrate",
				"# Migrate only dev and prod, and write taito.yaml",
				rootName+" config migrate --env dev,prod --write",
				rootName+" config migrate --file legacy/taito-config.sh --no-user-config",
				"# Draft ~/.taito/defaults.yaml from ~/.taito/taito-config.sh",
				rootName+" config migrate --user-defaults",
			),
			args: cobra.NoArgs,
			flags: func(flags *pflag.FlagSet) {
				flags.StringVar(&migrate.file, "file", "",
					"the taito-config.sh to migrate (default: the nearest one)")
				flags.StringSliceVarP(&migrate.environments, "env", "e", nil,
					"migrate only these environments (comma-separated)")
				flags.BoolVar(&migrate.write, "write", false,
					"write taito.yaml instead of printing it")
				flags.BoolVar(&migrate.force, "force", false,
					"with --write, replace an existing taito.yaml")
				flags.BoolVar(
					&migrate.acceptLost,
					"accept-lost-environments",
					false,
					"with --write, write taito.yaml although environments that taito-config.sh sets up by name stop working",
				)
				flags.BoolVar(
					&migrate.templatePatterns,
					"include-template-patterns",
					false,
					"also convert the environment patterns that only the 1.x project template sets up, such as f-* and h-*",
				)
				flags.BoolVar(&migrate.alone, "no-user-config", false,
					"do not source ~/.taito/taito-config.sh first")
				flags.BoolVar(
					&migrate.userDefaults,
					"user-defaults",
					false,
					"draft ~/.taito/defaults.yaml from ~/.taito/taito-config.sh instead of migrating a project",
				)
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
				"for each environment instead, use '" + rootName + " config migrate'.",
			example: examples(
				rootName+" config import > taito.yaml",
				rootName+" config import scripts/taito-config.sh",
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
			json: true,
			example: examples(
				rootName+" task list",
				rootName+" task list --output json",
				"# List the tasks of the dev environment",
				rootName+" task list --env dev",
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
				"starts, Taito checks that the variables of secretEnv are set and reads the secrets of secretRefs\n" +
				"from their stores. Without --env, a task that needs a secret in Google Secret Manager or\n" +
				"Kubernetes fails, also with --plan; pass --env to read it. The exit status is that of the task.",
			example: examples(
				rootName+" task run greet World",
				rootName+" task run --env dev greet World",
				"# Show what would run, with its directory and image",
				rootName+" task run --plan greet World",
			),
			args:        cobra.MinimumNArgs(1),
			passthrough: true,
			plan:        true,
			targets:     taskTargets,
			runConfig: func(cmd *cobra.Command, args []string, config project.Effective) error {
				plan, err := app.taskFor(config, args)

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
