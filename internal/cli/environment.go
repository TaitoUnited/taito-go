package cli

import (
	"fmt"
	"slices"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/TaitoUnited/taito-go/internal/ops"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
)

type workflowOptions struct {
	dryRun, yes bool
	imageTag    string
	// secrets deletes the secrets of the environment after a destroy.
	secrets bool
}

func (options *workflowOptions) bind(flags *pflag.FlagSet) {
	flags.BoolVar(&options.dryRun, "dry-run", false, "plan Terraform changes and render Helm releases without applying them")
	options.bindRead(flags)
	flags.StringVar(&options.imageTag, "image-tag", "", "pass an image tag to steps with imageTagVariable or imageTagValue")
}

// bindRead binds the options of the workflows that only read, which have
// nothing to preview or deploy.
func (options *workflowOptions) bindRead(flags *pflag.FlagSet) {
	flags.BoolVar(&options.yes, "yes", false, "confirm a workflow that destroys resources")
}

func (app *App) environmentCommand() *cobra.Command {
	// destructive actions ask for confirmation whatever their workflow does.
	action := func(name, short, long string, destructive bool, example string) *cobra.Command {
		var options workflowOptions

		// The workflows that only read have a JSON form, and nothing to
		// preview or deploy.
		reads := name == "output" || name == "info"
		flags, help := options.bind, workflowHelp

		switch {
		case reads:
			flags, help = options.bindRead, readWorkflowHelp
		case destructive:
			help = destroyWorkflowHelp
			flags = func(set *pflag.FlagSet) {
				options.bind(set)
				set.BoolVar(&options.secrets, "secrets", false,
					"also delete the secrets of the environment that no other environment shares, after the workflow")
			}
		}

		return app.command(spec{
			use: name, short: short, args: cobra.NoArgs, plan: true, json: reads, flags: flags, remote: true,
			long:    long + "\n\n" + help,
			example: example,
			runConfig: func(cmd *cobra.Command, _ []string, config project.Effective) error {
				workflow := config.Deployments.Lifecycle[name]

				if workflow == "" {
					return fmt.Errorf("configure deployments.lifecycle.%s in %s", name, config.Path)
				}

				return app.runWorkflow(cmd, config, workflow, options, destructive)
			},
		})
	}

	return app.group("environment", "Run configured environment workflows",
		action("apply", "Create or update an environment",
			"Apply runs the workflow that deployments.lifecycle.apply names, usually Terraform modules and Helm\n"+
				"releases that create or update the infrastructure and deployments of the environment.", false, examples(
				"taito environment apply --env dev",
				"# Preview the changes without applying them",
				"taito environment apply --env dev --dry-run",
			)),
		action("destroy", "Remove an environment",
			"Destroy runs the workflow that deployments.lifecycle.destroy names, usually steps that uninstall\n"+
				"Helm releases and destroy Terraform resources.", true, examples(
				"taito environment destroy --env dev",
				"# Confirm without a prompt, such as in CI/CD",
				"taito environment destroy --env dev --yes",
				"# Delete the secrets of the environment too",
				"taito environment destroy --env pr-12 --secrets",
			)),
		action("init", "Prepare an environment",
			"Init runs the workflow that deployments.lifecycle.init names, for one-time setup that apply needs,\n"+
				"such as a Terraform module that creates a state bucket.", false, examples(
				"taito environment init --env dev",
			)),
		action("output", "Print the outputs of an environment",
			"Output runs the workflow that deployments.lifecycle.output names, usually Terraform output steps\n"+
				"that print values such as URLs and resource names.\n\n"+workflowJSONHelp, false, examples(
				"taito environment output --env dev",
				"# One JSON document with the outputs of every step",
				"taito environment output --env dev --output json",
			)),
		action("info", "Show the state of an environment",
			"Info runs the workflow that deployments.lifecycle.info names, usually steps that change nothing,\n"+
				"such as Terraform output and Helm status.\n\n"+workflowJSONHelp, false, examples(
				"taito environment info --env prod",
				"taito environment info --env prod --output json",
				"# Show the commands of the workflow",
				"taito environment info --env prod --plan",
			)),
	)
}

// destroyWorkflowHelp describes the options of environment destroy.
const destroyWorkflowHelp = "It always asks for confirmation first, whatever steps the workflow has, unless --yes is given;\n" +
	"without a terminal, --yes is required. Terraform itself asks before it destroys resources unless the\n" +
	"destroyOptions of the module include -auto-approve. --image-tag passes an image tag to the\n" +
	"Terraform steps whose module sets imageTagVariable.\n\n" +
	"--dry-run cannot preview a destroy or uninstall step and refuses a workflow that has one; --plan\n" +
	"prints the commands instead.\n\n" +
	"Destroy leaves the secrets of the environment in their stores, so that applying the environment\n" +
	"again finds them. --secrets deletes them too, once the workflow has succeeded, like\n" +
	"'taito secret remove --all': every secret of the environment except those that another\n" +
	"environment has in the same store, such as the secrets of dev that pr-123 uses when pr-* extends\n" +
	"dev. The confirmation names the secrets that it deletes, and a note those that it keeps."

// readWorkflowHelp describes the options of the workflows that only read.
const readWorkflowHelp = "A workflow with a destroy, uninstall or compose down step asks for confirmation first, unless\n" +
	"--yes is given. --plan only prints the commands."

// runWorkflow runs the named deployment workflow. A destructive workflow,
// or one whose steps destroy resources, needs confirmation.
func (app *App) runWorkflow(cmd *cobra.Command, config project.Effective, name string, options workflowOptions, destructive bool) error {
	if options.imageTag != "" && !ops.ValidImageTag(options.imageTag) {
		return usageErrorf(cmd, "invalid deployment image tag %q", options.imageTag)
	}

	variables, err := app.composeVariables(config)

	if err != nil {
		return err
	}

	plan, err := ops.WorkflowWith(config, name, ops.WorkflowOptions{DryRun: options.dryRun, ImageTag: options.imageTag, Compose: variables})

	if err != nil {
		return err
	}

	for _, number := range plan.Skipped {
		if _, err := fmt.Fprintf(app.Stderr, "Skipping step %d, compose up: Docker Compose does not run in a dry run.\n", number); err != nil {
			return err
		}
	}

	var commands []process.Command

	// tasks holds the task of each command that runs one, and secrets the
	// secret that a command reads on stdin.
	tasks := map[int]taskPlan{}
	secrets := map[int][]ops.SecretInput{}

	var preflights []ops.ComposePreflight

	for _, step := range plan.Steps {
		if step.Preflight != nil {
			preflights = append(preflights, *step.Preflight)
		}

		if step.Task == "" {
			for index, input := range step.Secrets {
				secrets[len(commands)+index] = input
			}

			commands = append(commands, step.Commands...)

			continue
		}

		// A task has no dry-run form, so a dry run leaves it out.
		if options.dryRun {
			if _, err := fmt.Fprintf(app.Stderr, "Skipping task %q: tasks do not run in a dry run.\n", step.Task); err != nil {
				return err
			}

			continue
		}

		task, err := planTask(config, []string{step.Task})

		if err != nil {
			return err
		}

		arguments, err := task.invocation(!app.plan && process.Interactive(app.Stdout))

		if err != nil {
			return err
		}

		if !app.plan {
			if err := task.checkEnvironment(); err != nil {
				return err
			}
		}

		tasks[len(commands)] = task
		commands = append(commands, task.process(arguments))
	}

	// The secrets that destroy --secrets deletes after the workflow.
	var deleted []secretMethod

	if options.secrets {
		if deleted, err = app.environmentSecrets(config); err != nil {
			return err
		}
	}

	if app.plan {
		steps, err := app.secretDeleteSteps(config, deleted)

		if err != nil {
			return err
		}

		all := append(slices.Clone(commands), steps...)
		processes := newProcessPlan(config, app.planToolsImage(all), all)
		processes.Secrets = planSecrets(secrets, 0)
		processes.UserConfig, processes.Registry = variables.UserConfig, composeRegistryNote(preflights)

		return app.writePlan(processes)
	}

	if app.jsonOutput() {
		return app.writeWorkflowResults(cmd, config, name, plan)
	}

	if (plan.Destructive || destructive) && !options.yes {
		prompt := fmt.Sprintf("Run teardown workflow %q for %s", name, config.Environment)

		if len(deleted) > 0 {
			prompt += " and delete its secrets " + quotedAliases(deleted)
		}

		if err := app.confirmChange(cmd, prompt); err != nil {
			return err
		}
	}

	// The checks of the compose steps run before any step.
	prepareCompose, cleanup, err := app.composePrepare(cmd.Context(), config, commands, preflights)

	defer cleanup()

	if err != nil {
		return err
	}

	streams, hint := app.hintedStreams(commands)

	// Task secrets, and the secrets that compose steps copy to a server,
	// are read just before their step runs.
	err = hint(process.RunEach(cmd.Context(), app.Runner, commands, streams, func(index int, command *process.Command) error {
		task, found := tasks[index]

		if !found {
			if err := prepareCompose(index, command); err != nil {
				return err
			}

			return app.secretInput(cmd.Context(), config, secrets, index, command)
		}

		values, err := app.resolveTaskSecrets(cmd.Context(), task)

		if err != nil {
			return err
		}

		secrets := make([]string, 0, len(values))

		for _, name := range sortedKeys(values) {
			secrets = append(secrets, name+"="+values[name])
		}

		command.Secrets = append(command.Secrets[:len(command.Secrets):len(command.Secrets)], secrets...)

		return nil
	}))

	if err != nil || len(deleted) == 0 {
		return err
	}

	return app.removeSecrets(cmd.Context(), config, deleted)
}
