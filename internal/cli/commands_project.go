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
			"the tools only with --strict, for their versions and sign-ins. In container mode it checks that Docker has the\n" +
			"tools image, which it never pulls, and if so starts short-lived containers of it to check which\n" +
			"tools the image has and how they reach the ports of this computer. With --env it checks the tools\n" +
			"of that environment.\n\n" +
			"For a missing tool it tells how to install it, or how to add it to PATH when Homebrew installed it\n" +
			"outside PATH, as it does with psql of libpq. It also lists the tools of tools.versions in\n" +
			"taito.yaml, with the version that the project requires.\n\n" +
			"Doctor exits with status 0 even when tools are missing. With --strict it also checks tool versions\n" +
			"and exits with status 1 when a tool is missing, too old or not the version that the project\n" +
			"requires, which suits CI/CD. With --strict and --env it also shows, outside CI/CD, whether you\n" +
			"are signed in to what the environment uses; a sign-in that is not in order is a warning, and\n" +
			rootName + " auth puts it in order.",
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
				"It validates taito.yaml with its parts, the files of the " + project.PartsDirectory +
				" directory that hold a section each,\n" +
				"and lists them.\n\n" +
				"It validates taito.yaml as merged with its defaults: ~/.taito/defaults.yaml, the organization\n" +
				"defaults that the defaults section names and, for local, taito.user.yaml, and lists the files.\n" +
				"With --defaults it checks one defaults file alone instead, outside a project: its keys, types\n" +
				"and variables.\n\n" +
				"With --output json it prints an object with 'valid', 'configPath', 'parts', 'defaults' and, for an invalid\n" +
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
				"It lists the parts of the configuration, the files of the " + project.PartsDirectory +
				" directory. It also lists the files merged with taito.yaml, from ~/.taito/defaults.yaml to taito.user.yaml,\n" +
				"and the settings that each one set.\n\n" +
				"With --output json it prints the resolved sections under 'config', with the field names of\n" +
				"taito.yaml, the files under 'layers' and the file of each setting that a defaults file set under\n" +
				"'origins'. The plugins and zone sections are left out. Each variable is under\n" +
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
			use:   "print",
			short: "Print taito.yaml with its parts as one file",
			long: "Print writes the configuration of the project as one taito.yaml: the file with the parts of the\n" +
				project.PartsDirectory + " directory joined, as they are written, with their comments. Defaults are not\n" +
				"merged and variables are not replaced; see config explain for what an environment resolves to.\n\n" +
				"Use it to read a split configuration as a whole, to give it to a tool that reads one file, or\n" +
				"to go back to one file: save the output as taito.yaml and delete the directory. It checks the\n" +
				"base configuration as every command does, and changes nothing.",
			example: examples(
				rootName+" config print",
				"# Search the whole configuration",
				rootName+" config print | grep -n domain",
			),
			args: cobra.NoArgs,
			run: func(*cobra.Command, []string) error {
				file, err := app.load()

				if err != nil {
					return err
				}

				joined, err := file.Joined()

				if err != nil {
					return err
				}

				_, err = app.Stdout.Write(joined)

				return err
			},
		}),
		app.command(spec{
			use:   "migrate",
			short: "Migrate a project of Taito CLI (Bash) to taito.yaml",
			long: "Migrate converts a project of Taito CLI (Bash) to the Go version. It runs taito-config.sh with\n" +
				"Bash, as the Bash version does, once for each environment, and writes one taito.yaml that the\n" +
				"Go version reads alone: the first environment becomes the base configuration and the others\n" +
				"keep only their differences. It also edits the project files that read the configuration, and\n" +
				"lists what is left for you as a checklist. The guide has every step:\n" +
				project.MigrationGuide + "\n\n" +
				"taito.yaml gets databases, secrets, links, the Compose project of local, Kubernetes, images,\n" +
				"the Terraform modules and the Helm release with their workflows, and tasks for the package.json\n" +
				"scripts that the Bash version ran as commands. A setting that a project file reads becomes a\n" +
				"variable, without the taito_ prefix, or one of the TAITO_* values that Taito provides. Settings\n" +
				"that nothing reads are left out and listed, as are credentials and values that look like\n" +
				"secrets; --verbose names them. Environments that taito-config.sh sets up by name, such as\n" +
				"pr-123, become patterns, such as pr-*.\n\n" +
				"Without --write, migrate changes nothing: it prints taito.yaml to stdout and a report to stderr,\n" +
				"with every edit as file:line and the checklist. --write writes taito.yaml next to\n" +
				"taito-config.sh, edits the Compose files, values files, shell scripts, package.json and GitHub\n" +
				"workflows that read settings or run the taito command of the Bash version, adds /" + project.IgnoredDirectory + "/ to\n" +
				".gitignore, and writes the checklist to " + project.ChecklistName + ". It needs a Git work tree\n" +
				"without uncommitted changes, so that 'git diff' shows what it did and 'git checkout' undoes it;\n" +
				"--allow-dirty writes anyway. An existing taito.yaml is kept, with your changes to it, unless\n" +
				"--force is given; the edits and the checklist are redone on every run. taito-config.sh is never\n" +
				"changed or deleted: the checklist tells when to delete it.\n\n" +
				"--check compares the migrated project with taito-config.sh, for every environment and one\n" +
				"name of every pattern, without running a tool: the variables that the Compose files read, the\n" +
				"secrets and their stores, the database settings, links, Kubernetes namespaces, and the input\n" +
				"variables, backend and rendered values of the Terraform modules and Helm releases. It prints a\n" +
				"table of the differences and the open checklist items, and exits with 1 when a difference is\n" +
				"not accepted with --accept. Run it after each fix until both lists are empty.\n\n" +
				"~/.taito/taito-config.sh is read first, unless --no-user-config is given. With --user-defaults\n" +
				"migrate runs that file instead and drafts ~/.taito/defaults.yaml, the user defaults of the Go\n" +
				"version; --write writes it. Without --user-defaults it never writes outside the project.",
			example: examples(
				"# See what the migration would do: taito.yaml on stdout, the report on stderr",
				rootName+" config migrate > /dev/null",
				"# Write taito.yaml, edit the project files and write the checklist",
				rootName+" config migrate --write",
				"# Compare the migrated project with taito-config.sh",
				rootName+" config migrate --check",
				rootName+" config migrate --check --accept 'local/compose:*/DEBUG'",
				"# Write taito.yaml again after changing taito-config.sh",
				rootName+" config migrate --write --force",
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
					"write taito.yaml, edit the project files and write the checklist")
				flags.BoolVar(&migrate.force, "force", false,
					"with --write, replace an existing taito.yaml instead of keeping it")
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
					"also convert the environments that only the project template of the Bash version sets up: patterns such as f-* and h-*, and environments that taito_environments does not list, such as canary",
				)
				flags.BoolVar(&migrate.check, "check", false,
					"compare the migrated project with taito-config.sh instead of migrating")
				flags.StringArrayVar(
					&migrate.accept,
					"accept",
					nil,
					"with --check, accept the differences that match ENV/AREA/NAME, where * matches any text",
				)
				flags.BoolVar(
					&migrate.allowDirty,
					"allow-dirty",
					false,
					"with --write, change project files although the Git work tree has uncommitted changes",
				)
				flags.StringVar(
					&migrate.checklist,
					"checklist",
					"",
					"write the checklist to this file (default: "+project.ChecklistName+" in the project)",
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
	}
}

func (app *App) taskCommand() *cobra.Command {
	var yes bool

	run := app.command(spec{
		use:   "run NAME [ARG ...]",
		short: "Run a project or plugin task",
		long: "Run runs a task with the command or the steps, the working directory and the container image\n" +
			"that taito.yaml or the plugin manifest configures. Arguments after NAME are added to the end of\n" +
			"the command, unless the command says where they go, with \"$@\" or $1. A command whose end takes\n" +
			"none, such as one of several lines, and a task of several steps need such a reference: without\n" +
			"one, a task that is given arguments fails before anything runs. In a task of several steps only\n" +
			"the steps with a reference get them. NAME=VALUE arguments before the others set the values that\n" +
			"the task lists under requires.\n\n" +
			"With -h or --help as the only argument after NAME, run prints the help of the task: what it\n" +
			"runs, whether it takes arguments, and the ways to run it. To give -h to the task itself, put --\n" +
			"before NAME.\n\n" +
			"The tasks of deps run first, each once, and a task with confirm asks its question unless --yes\n" +
			"is given. With --plan every step is printed. Before a command starts, Taito checks that the\n" +
			"variables of secretEnv are set and reads the secrets of secretRefs from their stores. Without\n" +
			"--env, a task that needs a secret in Google Secret Manager or Kubernetes fails, also with\n" +
			"--plan; pass --env to read it. The exit status is that of the task.",
		example: examples(
			rootName+" task run greet World",
			rootName+" task run --env dev greet World",
			"# Show what would run, with its directory and image",
			rootName+" task run --plan greet World",
			"# Show the help of the task, and give -h to the task itself",
			rootName+" task run greet -h",
			rootName+" task run -- greet -h",
		),
		args:        cobra.MinimumNArgs(1),
		passthrough: true,
		plan:        true,
		targets:     taskTargets,
		flags: func(flags *pflag.FlagSet) {
			flags.BoolVar(&yes, "yes", false, "answer yes to the confirm question of the task")
		},
		runConfig: func(cmd *cobra.Command, args []string, config project.Effective) error {
			plan, err := app.taskFor(config, args)

			if err != nil {
				return err
			}

			plan.confirm = app.taskConfirmation(cmd, yes)

			if app.plan {
				return app.writeTaskPlan(plan)
			}

			return app.execTask(cmd.Context(), plan)
		},
	})
	execute := run.RunE

	// The help of a task comes before the hooks of plugins and everything
	// else that a run starts.
	run.RunE = func(cmd *cobra.Command, args []string) error {
		if app.asksTaskHelp(cmd, args) {
			return app.writeTaskHelp(cmd.Root(), args[0])
		}

		return execute(cmd, args)
	}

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
		run,
	)
}
