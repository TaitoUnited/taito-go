package cli

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/TaitoUnited/taito-go/internal/ops"
	"github.com/TaitoUnited/taito-go/internal/plugins"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/ui"
)

type workflowOptions struct {
	dryRun, yes bool
	imageTag    string
	// secrets deletes the secrets of the environment after a destroy.
	secrets bool
	// target is what a confirmation names, the environment when empty.
	target string
}

func (options *workflowOptions) bind(flags *pflag.FlagSet) {
	flags.BoolVar(&options.dryRun, "dry-run", false,
		"plan Terraform changes and render Helm releases without applying them")
	options.bindRead(flags)
	flags.StringVar(&options.imageTag, "image-tag", "",
		"pass an image tag to steps with imageTagVariable or imageTagValue")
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
				set.BoolVar(
					&options.secrets,
					"secrets",
					false,
					"also delete the secrets of the environment that no other environment shares, after the workflow",
				)
			}
		}

		return app.command(spec{
			use:      name,
			short:    short,
			args:     cobra.NoArgs,
			plan:     true,
			json:     reads,
			flags:    flags,
			remote:   true,
			ownHooks: true,
			long:     long + "\n\n" + help,
			example:  example,
			runConfig: func(cmd *cobra.Command, _ []string, config project.Effective) error {
				if config.Zone != nil {
					return zoneDirectoryError(
						config,
						map[string]string{"info": "status", "output": "status"}[name],
						name,
					)
				}

				workflow := config.Deployments.Lifecycle[name]

				if workflow == "" {
					return fmt.Errorf("configure deployments.lifecycle.%s in %s", name, config.Path)
				}

				return app.runWorkflow(cmd, config, workflow, options, destructive)
			},
		})
	}

	return app.group("environment", "Run configured environment workflows",
		action(
			"apply",
			"Create or update an environment",
			"Apply runs the workflow that deployments.lifecycle.apply names, usually Terraform modules and Helm\n"+
				"releases that create or update the infrastructure and deployments of the environment.",
			false,
			examples(
				rootName+" environment apply --env dev",
				"# Preview the changes without applying them",
				rootName+" environment apply --env dev --dry-run",
			),
		),
		action(
			"destroy",
			"Remove an environment",
			"Destroy runs the workflow that deployments.lifecycle.destroy names, usually steps that uninstall\n"+
				"Helm releases and destroy Terraform resources.",
			true,
			examples(
				rootName+" environment destroy --env dev",
				"# Confirm without a prompt, such as in CI/CD",
				rootName+" environment destroy --env dev --yes",
				"# Delete the secrets of the environment too",
				rootName+" environment destroy --env pr-12 --secrets",
			),
		),
		action(
			"init",
			"Prepare an environment",
			"Init runs the workflow that deployments.lifecycle.init names, for one-time setup that apply needs,\n"+
				"such as a Terraform module that creates a state bucket.",
			false,
			examples(
				rootName+" environment init --env dev",
			),
		),
		action(
			"output",
			"Print the outputs of an environment",
			"Output runs the workflow that deployments.lifecycle.output names, usually Terraform output steps\n"+
				"that print values such as URLs and resource names.\n\n"+workflowJSONHelp,
			false,
			examples(
				rootName+" environment output --env dev",
				"# One JSON document with the outputs of every step",
				rootName+" environment output --env dev --output json",
			),
		),
		action(
			"info",
			"Show the state of an environment",
			"Info runs the workflow that deployments.lifecycle.info names, usually steps that change nothing,\n"+
				"such as Terraform output and Helm status.\n\n"+workflowJSONHelp,
			false,
			examples(
				rootName+" environment info --env prod",
				rootName+" environment info --env prod --output json",
				"# Show the commands of the workflow",
				rootName+" environment info --env prod --plan",
			),
		),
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
	"'" + rootName + " secret remove --all': every secret of the environment except those that another\n" +
	"environment has in the same store, such as the secrets of dev that pr-123 uses when pr-* extends\n" +
	"dev. The confirmation names the secrets that it deletes, and a note those that it keeps."

// readWorkflowHelp describes the options of the workflows that only read.
const readWorkflowHelp = "A workflow with a destroy, uninstall or compose down step asks for confirmation first, unless\n" +
	"--yes is given. --plan only prints the commands."

// runWorkflow runs the named deployment workflow. A destructive workflow,
// or one whose steps destroy resources, needs confirmation.
func (app *App) runWorkflow(
	cmd *cobra.Command,
	config project.Effective,
	name string,
	options workflowOptions,
	destructive bool,
) error {
	if options.imageTag != "" && !ops.ValidImageTag(options.imageTag) {
		return usageErrorf(cmd, "invalid deployment image tag %q", options.imageTag)
	}

	variables, err := app.composeVariables(config)

	if err != nil {
		return err
	}

	plan, err := ops.WorkflowWith(
		config,
		name,
		ops.WorkflowOptions{DryRun: options.dryRun, ImageTag: options.imageTag, Compose: variables},
	)

	if err != nil {
		return err
	}

	for _, note := range plan.Notes {
		writeNote(app.Stderr, ui.Warn, "%s", note)
	}

	for _, number := range plan.Skipped {
		text := fmt.Sprintf(
			"Skipping step %d, compose up: Docker Compose does not run in a dry run.", number)

		if err := ui.Write(app.Stderr, ui.Status{Tone: ui.Warn, Text: text}); err != nil {
			return err
		}
	}

	var commands []process.Command

	// tasks holds the task of each command that runs one, secrets the
	// secret that a command reads on stdin, and steps the plugin step of
	// a command.
	tasks := map[int]taskPlan{}
	secrets := map[int][]ops.SecretInput{}
	steps := map[int]plugins.Item{}

	var (
		preflights []ops.ComposePreflight
		planned    []planPlugin
	)

	// A caller that set no hooks has no plugin steps either.
	hooks := app.hooks

	if hooks != nil && hooks.session != nil {
		hooks.session.ImageTag = options.imageTag
	}

	entries, unplaced := plugins.Place(workflowStepNames(plan), hooks.steps(config.Environment))

	if app.jsonOutput() && !app.plan && slices.ContainsFunc(entries, plugins.Entry.Plugin) {
		return usageErrorf(cmd, "workflow %q has plugin steps, which have no JSON output", name)
	}

	for _, entry := range entries {
		if entry.Plugin() {
			// A plugin step has no dry-run form, like a task.
			if options.dryRun {
				hooks.skip(app.Stderr, []plugins.Item{entry.Item})
				continue
			}

			command, err := hooks.session.PlanCommand(entry.Item)

			if err != nil {
				return err
			}

			if app.plan {
				planned = append(
					planned,
					app.planPlugin(cmd.Context(), hooks.session, len(commands), entry.Item),
				)
			}

			steps[len(commands)] = entry.Item
			commands = append(commands, command)

			continue
		}

		step := plan.Steps[entry.Step]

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
			text := fmt.Sprintf("Skipping task %q: tasks do not run in a dry run.", step.Task)

			if err := ui.Write(app.Stderr, ui.Status{Tone: ui.Warn, Text: text}); err != nil {
				return err
			}

			continue
		}

		task, err := planTask(config, []string{step.Task})

		if err != nil {
			return err
		}

		task.imageTag = options.imageTag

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
		deletions, err := app.secretDeleteSteps(config, deleted)

		if err != nil {
			return err
		}

		all := append(slices.Clone(commands), deletions...)
		processes := newProcessPlan(config, app.planToolsImage(all), all)
		processes.Secrets = planSecrets(secrets, 0)
		processes.UserConfig, processes.Registry = variables.UserConfig, composeRegistryNote(
			preflights,
		)
		processes.Plugins = planned

		for _, item := range unplaced {
			processes.Plugins = append(processes.Plugins, planPlugin{
				Step:      -1,
				Plugin:    item.Plugin.Name(),
				Kind:      string(item.Kind),
				Name:      item.Name,
				Placement: item.Anchor(),
				Description: fmt.Sprintf(
					"no step of workflow %q matches, so it does not run",
					name,
				),
			})
		}

		return app.writePlan(processes)
	}

	if app.jsonOutput() {
		return stopped(
			app.hookedRun(
				cmd,
				func() error { return app.writeWorkflowResults(cmd, config, name, plan) },
			),
		)
	}

	if (plan.Destructive || destructive) && !options.yes {
		prompt := fmt.Sprintf(
			"Run teardown workflow %q for %s",
			name,
			cmp.Or(options.target, config.Environment),
		)

		if len(deleted) > 0 {
			prompt += " and delete its secrets " + quotedAliases(deleted)
		}

		if err := app.confirmChange(cmd, prompt); err != nil {
			return err
		}
	}

	// The hooks run after the confirmation, so that a declined teardown
	// runs nothing.
	return stopped(app.hookedRun(cmd, func() error {
		return app.runWorkflowSteps(
			cmd,
			config,
			commands,
			workflowRun{tasks, secrets, steps, preflights, deleted},
		)
	}))
}

// workflowRun is what runWorkflowSteps runs with the commands of a
// workflow: the task, the secrets read on stdin and the plugin step of a
// command by its index, the checks of the compose steps, and the secrets
// to delete afterwards.
type workflowRun struct {
	tasks      map[int]taskPlan
	secrets    map[int][]ops.SecretInput
	steps      map[int]plugins.Item
	preflights []ops.ComposePreflight
	deleted    []secretMethod
}

// hookedRun runs the services and before hooks of the command, then run,
// then the after hooks when run succeeded.
func (app *App) hookedRun(cmd *cobra.Command, run func() error) error {
	if err := app.hooks.begin(cmd.Context(), app.Stderr); err != nil {
		return err
	}

	if err := run(); err != nil {
		return err
	}

	return app.hooks.finish(cmd.Context(), app.Stderr)
}

// runWorkflowSteps runs the commands of a workflow in order.
func (app *App) runWorkflowSteps(
	cmd *cobra.Command,
	config project.Effective,
	commands []process.Command,
	run workflowRun,
) error {
	tasks, secrets, deleted := run.tasks, run.secrets, run.deleted

	// The checks of the compose steps run before any step.
	prepareCompose, cleanup, err := app.composePrepare(
		cmd.Context(),
		config,
		commands,
		run.preflights,
	)

	defer cleanup()

	if err != nil {
		return err
	}

	streams, hint := app.hintedStreams(commands)

	// pending is the plugin step that ran last, whose outputs apply before
	// the next step.
	var pending *plugins.Pending

	finish := func() error {
		if pending == nil {
			return nil
		}

		step := pending
		pending = nil

		return step.Finish(cmd.Context())
	}

	defer func() {
		if pending != nil {
			pending.Close()
		}
	}()

	// Task secrets, and the secrets that compose steps copy to a server,
	// are read just before their step runs.
	err = hint(
		process.RunEach(
			cmd.Context(),
			app.Runner,
			commands,
			streams,
			func(index int, command *process.Command) error {
				if err := finish(); err != nil {
					return err
				}

				if item, found := run.steps[index]; found {
					prepared, err := app.hooks.session.Prepare(cmd.Context(), item)

					if err != nil {
						return err
					}

					pending, *command = prepared, prepared.Command()

					return nil
				}

				task, found := tasks[index]

				if !found {
					if err := prepareCompose(index, command); err != nil {
						return err
					}

					if err := app.resolveSecretRefs(cmd.Context(), config, command); err != nil {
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

				command.Secrets = append(
					command.Secrets[:len(command.Secrets):len(command.Secrets)],
					secrets...)

				return nil
			},
		),
	)

	if err == nil {
		err = finish()
	}

	if err != nil || len(deleted) == 0 {
		return err
	}

	return app.removeSecrets(cmd.Context(), config, deleted)
}

// workflowStepNames names the steps of a workflow for the anchors of
// plugin steps: terraform.MODULE, helm.RELEASE, compose.ACTION and
// task.NAME.
func workflowStepNames(plan ops.WorkflowPlan) []string {
	names := make([]string, len(plan.Steps))

	for index, step := range plan.Steps {
		switch {
		case step.Terraform != "":
			names[index] = plugins.StepName("terraform", step.Terraform)
		case step.Helm != "":
			names[index] = plugins.StepName("helm", step.Helm)
		case step.Compose:
			names[index] = plugins.StepName("compose", step.Action)
		default:
			names[index] = plugins.StepName("task", step.Task)
		}
	}

	return names
}
