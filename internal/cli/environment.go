package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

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
	// values and render are the values files of deploy --values and
	// --render, which every Helm upgrade step reads.
	values, render []string
	// secrets deletes the secrets of the environment after a destroy, and
	// databases drops its databases with create, with databaseUsers also
	// their managed users.
	secrets, databases, databaseUsers bool
	// state deletes the Terraform states that the destroy left without
	// resources.
	state bool
	// prepare makes the workflow that of environment apply, which first
	// generates the missing secrets and creates the databases with create,
	// unless skipSecrets and skipDatabases leave them out.
	prepare, skipSecrets, skipDatabases bool
	// target is what a confirmation names, the environment when empty.
	target string
}

func (options *workflowOptions) bind(flags *pflag.FlagSet) {
	flags.BoolVar(
		&options.dryRun,
		"dry-run",
		false,
		"plan Terraform changes, preview Pulumi changes and render Helm releases without applying them",
	)
	options.bindRead(flags)
	flags.StringVar(&options.imageTag, "image-tag", "",
		"pass an image tag to steps with imageTagVariable or imageTagValue, and to Pulumi programs")
}

// bindRead binds the options of the workflows that only read, which have
// nothing to preview or deploy.
func (options *workflowOptions) bindRead(flags *pflag.FlagSet) {
	flags.BoolVar(
		&options.yes,
		"yes",
		false,
		"confirm a workflow that destroys resources, and let Terraform and Pulumi change and destroy without asking",
	)
}

func (app *App) environmentCommand() *cobra.Command {
	// destructive actions ask for confirmation whatever their workflow does.
	action := func(name, short, long string, destructive bool, example string) *cobra.Command {
		var options workflowOptions

		// The workflows that only read have a JSON form, and nothing to
		// preview or deploy.
		reads := name == "output" || name == "info"
		flags, help := options.bind, workflowHelp
		options.prepare = name == "apply"

		switch {
		case reads:
			flags, help = options.bindRead, readWorkflowHelp
		case name == "apply":
			help = applyWorkflowHelp + "\n\n" + workflowHelp
			flags = func(set *pflag.FlagSet) {
				options.bind(set)
				set.Lookup("yes").Usage = "confirm generating secrets, creating databases and a workflow that destroys resources"
				set.BoolVar(&options.skipSecrets, "skip-secrets", false,
					"do not generate the values of the secrets that have none")
				set.BoolVar(&options.skipDatabases, "skip-databases", false,
					"do not create the databases with create, nor their users")
			}
		case name == "down":
			help = downWorkflowHelp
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
				set.BoolVar(
					&options.databases,
					"databases",
					false,
					"also drop the databases with create that no other environment reaches, after the workflow",
				)
				set.BoolVar(
					&options.databaseUsers,
					"database-users",
					false,
					"with --databases, also drop the users of roles that Taito created",
				)
				set.BoolVar(
					&options.state,
					"state",
					false,
					"also delete the Terraform states in Google Cloud Storage, and remove the Pulumi stacks, that hold no resources, after the workflow",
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

				// Apply without a workflow still generates the secrets and
				// creates the databases; runWorkflow fails when it has
				// neither to do.
				if workflow == "" && name != "apply" {
					return fmt.Errorf("configure deployments.lifecycle.%s in %s", name, config.Path)
				}

				if options.databaseUsers && !options.databases {
					return usageErrorf(cmd, "--database-users needs --databases")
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
				"releases that create or update the infrastructure and deployments of the environment. Without\n"+
				"that workflow it only prepares the secrets and the databases.",
			false,
			examples(
				rootName+" environment apply --env dev",
				"# Preview the changes without applying them",
				rootName+" environment apply --env dev --dry-run",
				"# Show what apply would generate, create and run",
				rootName+" environment apply --env dev --plan",
				"# Only run the workflow",
				rootName+" environment apply --env dev --skip-secrets --skip-databases",
			),
		),
		action(
			"down",
			"Remove what is deployed of an environment",
			"Down runs the workflow that deployments.lifecycle.down names: steps that remove what a deployment\n"+
				"put in the environment, such as helm uninstall for a release, terraform destroy for the module of\n"+
				"a Cloud Run service, compose down on a server, or a task. The environment itself stays, with its\n"+
				"infrastructure, secrets and databases, so that '"+rootName+" deploy' brings it up again; to remove it all,\n"+
				"use '"+rootName+" environment destroy'.",
			true,
			examples(
				rootName+" environment down --env pr-12",
				"# Confirm without a prompt, such as in the CI/CD job of a closed pull request",
				rootName+" environment down --env pr-12 --yes",
				"# Show the commands of the workflow",
				rootName+" environment down --env pr-12 --plan",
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
				"# Delete the secrets of the environment and drop its databases too",
				rootName+" environment destroy --env pr-12 --secrets --databases",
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
		app.environmentList(),
	)
}

// applyWorkflowHelp describes what environment apply does before its
// workflow.
const applyWorkflowHelp = "Before the workflow, apply prepares what the workflow and the deployments need, in this order:\n\n" +
	"  1. Secrets. It generates a value for each secret with a type that has none, like\n" +
	"     '" + rootName + " secret generate --all', and never changes a value that exists. A secret that needs an\n" +
	"     answer, such as a manual one, is asked for in a terminal; without one, and in CI/CD, apply fails\n" +
	"     before it stores anything, and tells how to store the value. --skip-secrets leaves the step out.\n" +
	"  2. Databases. For each database with 'create: true', it creates the database when its server does\n" +
	"     not have it, like '" + rootName + " database create', which also runs its initFile, and otherwise creates or\n" +
	"     updates its users, like '" + rootName + " database users', when roles.manager has a password setting. The\n" +
	"     secrets come first because the users get their passwords from them. --skip-databases leaves the\n" +
	"     step out.\n\n" +
	"Both run again safely: what exists is left as it is. In a terminal, apply asks before it generates\n" +
	"secrets and before it creates a database, unless --yes is given; without a terminal and in CI/CD it\n" +
	"goes on without asking. --plan lists the secrets with their methods and prints the database\n" +
	"commands, and --dry-run tells what it would generate and create, and changes nothing."

// imageTagPlaceholderHelp describes a Terraform destroy without a tag.
const imageTagPlaceholderHelp = "Without it, the files that a Terraform destroy step renders read " +
	project.TaitoImageTag + "\n" +
	"as '" + project.DestroyImageTag + "', since a destroy deploys no image."

// downWorkflowHelp describes the options of environment down.
const downWorkflowHelp = "It always asks for confirmation first, whatever steps the workflow has, unless --yes is given;\n" +
	"without a terminal, --yes is required. With --yes Terraform does not ask either; without it, Terraform asks before it\n" +
	"destroys resources unless the destroyOptions of the module include -auto-approve. --image-tag passes an image tag to the\n" +
	"Terraform steps whose module sets imageTagVariable, which a module may need to plan its destroy.\n" +
	imageTagPlaceholderHelp + "\n\n" +
	"--dry-run cannot preview a destroy or uninstall step and refuses a workflow that has one; --plan\n" +
	"prints the commands instead."

// destroyWorkflowHelp describes the options of environment destroy.
const destroyWorkflowHelp = "It always asks for confirmation first, whatever steps the workflow has, unless --yes is given;\n" +
	"without a terminal, --yes is required. With --yes Terraform does not ask either; without it, Terraform asks before it\n" +
	"destroys resources unless the destroyOptions of the module include -auto-approve. --image-tag passes an image tag to the\n" +
	"Terraform steps whose module sets imageTagVariable.\n" +
	imageTagPlaceholderHelp + "\n\n" +
	"--dry-run cannot preview a destroy or uninstall step and refuses a workflow that has one; --plan\n" +
	"prints the commands instead.\n\n" +
	"Destroy leaves the secrets of the environment in their stores, so that applying the environment\n" +
	"again finds them. --secrets deletes them too, once the workflow has succeeded, like\n" +
	"'" + rootName + " secret remove --all': every secret of the environment except those that another\n" +
	"environment has in the same store, such as the secrets of dev that pr-123 uses when pr-* extends\n" +
	"dev. The confirmation names the secrets that it deletes, and a note those that it keeps.\n\n" +
	"Destroy leaves the databases too. --databases drops the databases with 'create: true', the ones\n" +
	"that '" + rootName + " environment apply' creates, once the workflow has succeeded and before the secrets go,\n" +
	"like '" + rootName + " database drop': the data is lost. It keeps a database that another environment reaches\n" +
	"too, and says so. --database-users also drops the users of roles that Taito created, those with a\n" +
	"passwordEnv or passwordSecret; PostgreSQL refuses to drop a user that another database still uses,\n" +
	"so leave it out when environments share their users.\n\n" +
	"A Terraform state stays after a destroy, and '" + rootName + " environment list' keeps listing an\n" +
	"environment of a pattern, such as pr-12, for as long as it has one. --state deletes the states of\n" +
	"the Terraform modules that have a gcs backend, last of all: each state that holds no resources, so\n" +
	"one that another environment shares, or that the workflow did not destroy, stays, with a note. It\n" +
	"deletes the current object only, so a bucket with versioning keeps the earlier versions.\n\n" +
	"For a Pulumi program that the workflow destroys, --state removes the stack of the environment with\n" +
	"pulumi stack rm --preserve-config, when the stack exists and holds no resources; the settings file\n" +
	"of the stack stays. A program with createStack removes its stack in its destroy step already."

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

	variables := ops.ComposeEnvironment(config)

	var (
		plan ops.WorkflowPlan
		err  error
	)

	// Only environment apply comes without a workflow: it then does what
	// it does before one.
	if name != "" {
		plan, err = ops.WorkflowWith(
			config,
			name,
			ops.WorkflowOptions{
				DryRun:   options.dryRun,
				ImageTag: options.imageTag,
				Compose:  variables,
				Approve:  options.yes,
				Helm:     ops.HelmExtra{Values: options.values, Render: options.render},
				// A plan shows the commands of a run without a terminal
				// when it is made without one.
				Interactive: app.interactive(),
			},
		)

		if err != nil {
			return err
		}
	}

	for _, step := range plan.Steps {
		if err := app.refuseTerraformQuestion(cmd, step.Commands); err != nil {
			return err
		}

		if err := app.refusePulumiQuestion(cmd, step.Commands); err != nil {
			return err
		}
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

		task, err := app.taskFor(config, []string{step.Task})

		if err != nil {
			return err
		}

		if task.compound {
			return fmt.Errorf(
				"task %q has steps, dependencies or checks, and a workflow step runs a task of one "+
					"command; give the workflow a task with one command that runs '%s task run %s'",
				step.Task,
				rootName,
				step.Task,
			)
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

	// What apply does before the workflow.
	var prepared preparation

	if options.prepare {
		if prepared, err = app.environmentPreparation(config, options); err != nil {
			return err
		}
	}

	if name == "" && prepared.empty() {
		return fmt.Errorf(
			"%s has nothing to apply in %s: configure deployments.lifecycle.apply, a secret with "+
				"a type or a database with create in %s",
			rootName+" environment apply",
			config.Environment,
			config.Path,
		)
	}

	// The databases that destroy --databases drops, and the secrets that
	// destroy --secrets deletes, after the workflow.
	var (
		dropped []string
		deleted []secretMethod
	)

	if options.databases {
		if dropped, err = app.droppedDatabases(config); err != nil {
			return err
		}

		if options.databaseUsers {
			if err := app.noteKeptUsers(config, dropped); err != nil {
				return err
			}
		}
	}

	if options.secrets {
		if deleted, err = app.environmentSecrets(config); err != nil {
			return err
		}
	}

	// The states that destroy --state deletes when they hold no resources.
	var states []moduleState

	// stacks are the Pulumi programs whose stacks it removes when they
	// hold no resources.
	var stacks []string

	if options.state {
		states = moduleStates(config)

		// Only the stacks that the workflow destroys: a program that
		// another workflow deploys, such as one that a person deploys,
		// keeps its stack.
		for _, step := range plan.Steps {
			if step.Pulumi != "" && step.Action == "destroy" &&
				!slices.Contains(stacks, step.Pulumi) {
				stacks = append(stacks, step.Pulumi)
			}
		}

		if len(states)+len(stacks) == 0 {
			return fmt.Errorf(
				"--state deletes Terraform states in Google Cloud Storage and removes Pulumi stacks, "+
					"and %s has no Terraform module with a gcs backend with a bucket and a prefix, "+
					"and its workflow destroys no Pulumi program",
				config.Environment,
			)
		}
	}

	// A dry run drops no database and deletes no secret: it names them.
	// The plan and the run decide that here, in one place, so that a plan
	// of a dry run shows what the dry run does.
	var skipped string

	if options.dryRun && len(dropped)+len(deleted)+len(states)+len(stacks) > 0 {
		var would []string

		if len(dropped) > 0 {
			would = append(would, "drop the databases "+quotedNames(config, dropped))
		}

		if len(deleted) > 0 {
			would = append(would, "delete the secrets "+quotedAliases(deleted))
		}

		if len(states) > 0 {
			would = append(would, "delete the Terraform states that hold no resources")
		}

		if len(stacks) > 0 {
			would = append(would, "remove the Pulumi stacks that hold no resources")
		}

		skipped = "Dry run: would " + strings.Join(would, " and ") + "."
		dropped, deleted, states, stacks = nil, nil, nil, nil
	}

	if app.plan {
		before, err := app.planPreparation(cmd.Context(), config, prepared)

		if err != nil {
			return err
		}

		all := slices.Clone(commands)

		for _, alias := range dropped {
			drops, err := app.dropSteps(cmd.Context(), config, alias, options.databaseUsers, false)

			if err != nil {
				return err
			}

			all = append(all, drops...)
		}

		deletions, err := app.secretDeleteSteps(config, deleted)

		if err != nil {
			return err
		}

		all = append(all, deletions...)

		for _, state := range states {
			all = append(all, state.read(config), state.remove(config))
		}

		for _, alias := range stacks {
			list, _, err := ops.PulumiList(config, alias)

			if err != nil {
				return err
			}

			remove, err := ops.PulumiRemove(config, alias)

			if err != nil {
				return err
			}

			all = append(all, list, remove)
		}

		processes := newProcessPlan(config, app.planToolsImage(all), all)
		processes.Before, processes.Workflow = before, name
		processes.Secrets = planSecrets(secrets, 0)
		processes.Registry = composeRegistryNote(preflights)
		processes.Plugins = planned
		processes.Tasks = workflowTasks(tasks)

		if skipped != "" {
			processes.Notes = append(processes.Notes, skipped)
		}

		if len(states) > 0 {
			processes.Notes = append(
				processes.Notes,
				"A Terraform state is deleted only when it holds no resources after the workflow.",
			)
		}

		if len(stacks) > 0 {
			processes.Notes = append(
				processes.Notes,
				"A Pulumi stack is removed only when it exists and holds no resources after the "+
					"workflow. Its settings file stays.",
			)
		}

		// A secret in a file is deleted without a process.
		for _, item := range deleted {
			if ref := config.Secrets[item.alias]; ref.File != nil {
				processes.After = append(processes.After, fmt.Sprintf(
					"delete the file %s of secret %q", ref.File.Path, item.alias))
			}
		}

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

	if skipped != "" {
		if err := ui.Write(app.Stderr, ui.Status{Tone: ui.Warn, Text: skipped}); err != nil {
			return err
		}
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

		if len(dropped) > 0 {
			prompt += ", drop its databases " + quotedNames(config, dropped)

			if options.databaseUsers {
				prompt += " with their users"
			}
		}

		if len(deleted) > 0 {
			prompt += " and delete its secrets " + quotedAliases(deleted)
		}

		if len(states) > 0 {
			prompt += ", and delete the Terraform states that it leaves without resources"
		}

		if len(stacks) > 0 {
			prompt += ", and remove the Pulumi stacks that it leaves without resources"
		}

		if err := app.confirmChange(cmd, prompt); err != nil {
			return err
		}
	}

	// The hooks run after the confirmation, so that a declined teardown
	// runs nothing.
	return stopped(app.hookedRun(cmd, func() error {
		if !prepared.empty() {
			if err := app.prepareEnvironment(cmd, config, prepared, options); err != nil {
				return err
			}
		}

		return app.runWorkflowSteps(
			cmd,
			config,
			commands,
			workflowRun{
				tasks, secrets, steps, preflights, deleted, dropped,
				options.databaseUsers, options.dryRun, states, stacks,
			},
		)
	}))
}

// workflowRun is what runWorkflowSteps runs with the commands of a
// workflow: the task, the secrets read on stdin and the plugin step of a
// command by its index, the checks of the compose steps, and the
// databases to drop and the secrets to delete afterwards.
type workflowRun struct {
	tasks      map[int]taskPlan
	secrets    map[int][]ops.SecretInput
	steps      map[int]plugins.Item
	preflights []ops.ComposePreflight
	deleted    []secretMethod
	// dropped are the databases to drop afterwards, before the secrets,
	// which may hold their passwords, and dropUsers drops their users too.
	dropped   []string
	dropUsers bool
	// dryRun tells that the run changes nothing, so it drops and deletes
	// nothing whatever the lists hold.
	dryRun bool
	// states are the Terraform states to delete last, when they hold no
	// resources, and stacks the Pulumi programs whose stacks to remove
	// then.
	states []moduleState
	stacks []string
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

	// removals remove the secret files of the tasks, once the workflow has
	// ended.
	var removals []func()

	defer func() {
		for _, remove := range removals {
			remove()
		}
	}()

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

				prepared, remove, err := app.prepareTask(
					cmd.Context(),
					task,
					process.Interactive(app.Stdout),
				)

				removals = append(removals, remove)

				if err != nil {
					return err
				}

				*command = prepared

				return nil
			},
		),
	)

	if err == nil {
		err = finish()
	}

	if err != nil {
		return err
	}

	if run.dryRun {
		return nil
	}

	if err := app.dropDatabases(cmd.Context(), config, run.dropped, run.dropUsers); err != nil {
		return err
	}

	if len(deleted) > 0 {
		if err := app.removeSecrets(cmd.Context(), config, deleted); err != nil {
			return err
		}
	}

	if err := app.removeStates(cmd.Context(), config, run.states); err != nil {
		return err
	}

	return app.removeStacks(cmd.Context(), config, run.stacks)
}

// removeStacks removes the stacks of the Pulumi programs that hold no
// resources, and tells of each that it keeps. A program without a stack
// for the environment is passed by, as one whose destroy step removed it.
// The settings file of a stack stays.
func (app *App) removeStacks(
	ctx context.Context,
	config project.Effective,
	aliases []string,
) error {
	for _, alias := range aliases {
		list, name, err := ops.PulumiList(config, alias)

		if err != nil {
			return err
		}

		data, err := app.Runner.Output(ctx, list, app.Stderr)

		if err != nil {
			return fmt.Errorf("list the Pulumi stacks of %s: %w", alias, err)
		}

		var found []pulumiStack

		if err := json.Unmarshal(data, &found); err != nil {
			return fmt.Errorf("decode the Pulumi stacks of %s: %w", alias, err)
		}

		index := slices.IndexFunc(found, func(stack pulumiStack) bool {
			return stackName(stack.Name) == name
		})

		switch {
		case index < 0:
			continue
		// A stack whose resources are not counted is not taken for empty.
		case found[index].ResourceCount == nil:
			writeNote(
				app.Stderr, ui.Warn,
				"kept the Pulumi stack %s of %s, whose resources Pulumi does not count: "+
					"remove it with 'pulumi stack rm' when it is empty",
				name, alias,
			)

			continue
		case *found[index].ResourceCount > 0:
			writeNote(
				app.Stderr, ui.Warn,
				"kept the Pulumi stack %s of %s, which still holds resources", name, alias,
			)

			continue
		}

		remove, err := ops.PulumiRemove(config, alias)

		if err != nil {
			return err
		}

		if err := app.Runner.Run(ctx, remove, app.streams()); err != nil {
			return fmt.Errorf("remove the Pulumi stack %s of %s: %w", name, alias, err)
		}

		writeNote(app.Stderr, ui.Good, "removed the Pulumi stack %s of %s", name, alias)
	}

	return nil
}

// pulumiStack is a stack as "pulumi stack ls --output json" lists it.
type pulumiStack struct {
	Name          string `json:"name"`
	ResourceCount *int   `json:"resourceCount"`
}

// stackName is the name of a stack without the organization and the
// project that Pulumi Cloud puts before it.
func stackName(name string) string {
	return name[strings.LastIndex(name, "/")+1:]
}

// moduleState is the Terraform state of a module in Google Cloud Storage.
type moduleState struct {
	module, object string
}

// moduleStates returns the states of the Terraform modules of config
// that have a gcs backend, by the name of the module.
func moduleStates(config project.Effective) []moduleState {
	var states []moduleState

	for _, alias := range sortedKeys(config.Deployments.Terraform) {
		if folder := stateFolder(config, alias); folder != "" {
			states = append(states, moduleState{alias, folder + stateObject})
		}
	}

	return states
}

func (state moduleState) read(config project.Effective) process.Command {
	return process.New(config.Directory, "gcloud", "storage", "cat", state.object)
}

// remove deletes the current object. Without --recursive and
// --all-versions a bucket with versioning keeps the earlier versions.
func (state moduleState) remove(config project.Effective) process.Command {
	return process.New(config.Directory, "gcloud", "storage", "rm", state.object)
}

// removeStates deletes the states that hold no resources, and tells of
// each that it keeps. A module without a state is passed by.
func (app *App) removeStates(
	ctx context.Context,
	config project.Effective,
	states []moduleState,
) error {
	for _, state := range states {
		data, err := app.Runner.Output(ctx, state.read(config), nil)

		switch {
		case err != nil && strings.Contains(err.Error(), noStateObject):
			continue
		case err != nil:
			return fmt.Errorf("read the Terraform state of %s: %w", state.module, err)
		}

		if read, resources := readStates(data); read != 1 || resources {
			writeNote(
				app.Stderr, ui.Warn,
				"kept the Terraform state of %s, which still holds resources: %s",
				state.module, state.object,
			)

			continue
		}

		if err := app.Runner.Run(ctx, state.remove(config), app.streams()); err != nil {
			return fmt.Errorf("delete the Terraform state of %s: %w", state.module, err)
		}

		writeNote(app.Stderr, ui.Good, "deleted the Terraform state of %s", state.module)
	}

	return nil
}

// workflowStepNames names the steps of a workflow for the anchors of
// plugin steps: terraform.MODULE, helm.RELEASE, pulumi.PROGRAM, compose.ACTION and
// task.NAME.
func workflowStepNames(plan ops.WorkflowPlan) []string {
	names := make([]string, len(plan.Steps))

	for index, step := range plan.Steps {
		switch {
		case step.Terraform != "":
			names[index] = plugins.StepName("terraform", step.Terraform)
		case step.Helm != "":
			names[index] = plugins.StepName("helm", step.Helm)
		case step.Pulumi != "":
			names[index] = plugins.StepName("pulumi", step.Pulumi)
		case step.Compose:
			names[index] = plugins.StepName("compose", step.Action)
		default:
			names[index] = plugins.StepName("task", step.Task)
		}
	}

	return names
}
