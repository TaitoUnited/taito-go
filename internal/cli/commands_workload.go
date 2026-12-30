package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/TaitoUnited/taito-go/internal/cloudrun"
	"github.com/TaitoUnited/taito-go/internal/compose"
	"github.com/TaitoUnited/taito-go/internal/kube"
	"github.com/TaitoUnited/taito-go/internal/ops"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/ui"
)

func (app *App) composeCommand() *cobra.Command {
	type composeAction struct {
		use, short  string
		long        string
		example     string
		args        cobra.PositionalArgs
		passthrough bool
		// build turns the positional arguments into a request.
		build func(request *compose.Request, args []string)
		flags func(flags *pflag.FlagSet, request *compose.Request, options *composeOptions)
	}

	service := func(request *compose.Request, args []string) {
		if len(args) > 0 {
			request.Service = args[0]
		}
	}
	withCommand := func(request *compose.Request, args []string) {
		request.Service, request.Command = args[0], args[1:]
	}
	confirm := func(flags *pflag.FlagSet, options *composeOptions) {
		flags.BoolVar(&options.yes, "yes", false, "confirm the change on a server without asking")
	}
	build := func(flags *pflag.FlagSet, request *compose.Request) {
		flags.BoolVar(&request.Build, "build", false, "build the images first, also on a server")
	}
	projectFlags := func(flags *pflag.FlagSet, request *compose.Request, options *composeOptions) {
		flags.BoolVar(&request.Detach, "detach", false, "run containers in the background")
		// start -b of the Bash version, which scripts and habits still have.
		flags.BoolVarP(&request.Detach, "background", "b", false,
			"the --detach of the Bash version")
		_ = flags.MarkHidden("background")
		flags.BoolVar(&request.Clean, "clean", false,
			"recreate containers, images and anonymous volumes")
		flags.BoolVar(&options.prod, "prod", false,
			"set the dockerfile variable to Dockerfile.build")
		build(flags, request)
		confirm(flags, options)
	}
	index := func(flags *pflag.FlagSet, request *compose.Request, _ *composeOptions) {
		flags.IntVar(&request.Index, "index", 0, "select a service replica, starting at zero")
	}

	actions := []composeAction{
		{
			use:   "start [SERVICE]",
			short: "Start the project or one service",
			args:  cobra.MaximumNArgs(1),
			build: service,
			flags: projectFlags,
			long: "Start runs docker compose up for every service, or for one, in the foreground until Ctrl-C.\n" +
				"--detach runs the containers in the background instead; on a server they always run in the\n" +
				"background. --clean first recreates the containers and their anonymous volumes, rebuilding the\n" +
				"images on this computer, and removes containers of services that the Compose files no longer\n" +
				"define; on a server it asks for confirmation unless --yes is given.\n\n" +
				"On a server Compose builds no images unless --build is given, so that the server runs only\n" +
				"images from their registry, as a deployment does; on this computer it builds the images that\n" +
				"are missing, and every image with --build. --prod sets the dockerfile variable of the Compose\n" +
				"files to Dockerfile.build instead of Dockerfile, to build the production images.\n\n" +
				"Before it starts the containers it checks the variables that the Compose files read: on a server\n" +
				"it refuses one that is not set, and on this computer it warns.",
			example: examples(
				rootName+" compose start",
				"# Start in the background after removing old containers and images",
				rootName+" compose start --detach --clean",
				rootName+" compose start server",
				"# Build and start the production images",
				rootName+" compose start --prod --build",
			),
		},
		{
			use:   "restart [SERVICE]",
			short: "Restart the project or one service",
			args:  cobra.MaximumNArgs(1),
			build: service,
			flags: projectFlags,
			long: "Restart stops every service, or one, and starts it again with docker compose up. It takes the\n" +
				"options of '" + rootName + " compose start'.",
			example: examples(
				rootName+" compose restart",
				rootName+" compose restart server",
			),
		},
		{
			use:   "stop [SERVICE]",
			short: "Stop the project or one service",
			args:  cobra.MaximumNArgs(1),
			build: service,
			flags: func(flags *pflag.FlagSet, _ *compose.Request, options *composeOptions) { confirm(flags, options) },
			long: "Stop stops the containers of every service, or of one, without removing them. To remove the\n" +
				"containers too, use '" + rootName + " compose down'. On a server it asks for confirmation unless --yes is\n" +
				"given.",
			example: examples(
				rootName+" compose stop",
				rootName+" compose stop worker",
				"# Stop worker on the server of prod without a prompt",
				rootName+" compose stop worker --env prod --yes",
			),
		},
		{
			use:   "status [SERVICE]",
			short: "List the containers of the project",
			args:  cobra.MaximumNArgs(1),
			build: service,
			long: "Status lists the containers of every service, or of one, with their state and ports, as docker\n" +
				"compose ps prints them.",
			example: examples(
				rootName+" compose status",
				rootName+" compose status server",
			),
		},
		{
			use:   "recreate SERVICE",
			short: "Rebuild the image of a service and replace its container",
			args:  cobra.ExactArgs(1),
			long: "Recreate stops and removes the container of one service, rebuilds its image, and starts a new\n" +
				"container. Use it after changing the Dockerfile or the dependencies of a service. On a server it\n" +
				"replaces the container from the image that the server has, and builds the image there only with\n" +
				"--build; it asks for confirmation unless --yes is given.",
			build: func(request *compose.Request, args []string) {
				request.Action, request.Service = "clean", args[0]
			},
			flags: func(flags *pflag.FlagSet, request *compose.Request, options *composeOptions) {
				build(flags, request)
				confirm(flags, options)
			},
			example: examples(
				"# Rebuild the image of server and replace its container",
				rootName+" compose recreate server",
				"# Replace the container of server on the server of prod",
				rootName+" compose recreate server --env prod --yes",
			),
		},
		{
			use:         "exec SERVICE COMMAND [ARG ...]",
			short:       "Run a command in a running container",
			args:        cobra.MinimumNArgs(2),
			passthrough: true,
			build:       withCommand,
			flags:       index,
			long: "Exec runs a command in the running container of a service with docker compose exec. The service\n" +
				"must be running; to run a command in a new container, use '" + rootName + " compose run'.",
			example: examples(
				rootName+" compose exec server npm test",
				"# Run in the second replica; put options before SERVICE",
				rootName+" compose exec --index 1 server env",
			),
		},
		{
			use:         "run SERVICE COMMAND [ARG ...]",
			short:       "Run a command in a new container",
			args:        cobra.MinimumNArgs(2),
			passthrough: true,
			build:       withCommand,
			long: "Run starts a new container of a service with COMMAND as its entrypoint, without starting the\n" +
				"services it depends on, and removes the container when the command exits. Use it for one-off\n" +
				"commands when the service is not running.",
			example: examples(
				rootName + " compose run server npm run migrate",
			),
		},
		{
			use:   "shell SERVICE",
			short: "Open a shell in a running container",
			args:  cobra.ExactArgs(1),
			flags: index,
			long:  "Shell runs /bin/sh in the running container of a service. Exit the shell to return.",
			build: func(request *compose.Request, args []string) {
				request.Action, request.Service, request.Command = "exec", args[0], []string{
					"/bin/sh",
				}
			},
			example: examples(
				rootName + " compose shell server",
			),
		},
		{
			use:   "logs SERVICE",
			short: "Follow the logs of a service",
			args:  cobra.ExactArgs(1),
			build: service,
			flags: func(flags *pflag.FlagSet, request *compose.Request, options *composeOptions) {
				index(flags, request, options)
				options.follow.flags(flags)
			},
			long: "Logs prints the last 400 log lines of a service and follows new ones until Ctrl-C.\n" +
				followHelp,
			example: examples(
				rootName+" compose logs server",
				rootName+" compose logs --index 1 server",
			),
		},
		{
			use:   "copy-to SERVICE SOURCE DESTINATION",
			short: "Copy a local file or directory into a container",
			args:  cobra.ExactArgs(3),
			build: withCommand,
			flags: index,
			long:  "Copy-to copies a local file or directory into the container of a service with docker compose cp.",
			example: examples(
				rootName + " compose copy-to server ./fixtures /tmp/fixtures",
			),
		},
		{
			use:   "copy-from SERVICE SOURCE DESTINATION",
			short: "Copy a file or directory from a container",
			args:  cobra.ExactArgs(3),
			build: withCommand,
			flags: index,
			long: "Copy-from copies a file or directory of the container of a service to a local path with docker\n" +
				"compose cp.",
			example: examples(
				rootName + " compose copy-from server /app/coverage ./coverage",
			),
		},
		{
			use:   "config",
			short: "Print the Compose configuration that the commands use",
			args:  cobra.NoArgs,
			long: "Config prints the configuration that Docker Compose resolves for the project, as docker compose\n" +
				"config does: the Compose files merged, with their variables replaced by the variables section and\n" +
				"the TAITO_* values, and with what compose.services of " + project.ConfigName + " adds to the services. It reads\n" +
				"no secret: a secret of compose.services shows as the file or the variable that holds it, and\n" +
				"a variable of secretRefs as empty.",
			example: examples(
				rootName + " compose config",
			),
		},
		{
			use:   "down",
			short: "Stop and remove the containers of the project",
			args:  cobra.NoArgs,
			long: "Down stops and removes the containers and networks of the project with docker compose down.\n" +
				"Volumes, such as local database data, are kept unless --volumes is given. On a server it asks\n" +
				"for confirmation unless --yes is given.",
			flags: func(flags *pflag.FlagSet, request *compose.Request, options *composeOptions) {
				flags.BoolVar(&request.RemoveVolumes, "volumes", false, "also remove volumes")
				confirm(flags, options)
			},
			example: examples(
				rootName+" compose down",
				"# Also remove volumes, such as local database data",
				rootName+" compose down --volumes",
				"# Remove the containers on the server of prod without a prompt",
				rootName+" compose down --env prod --yes",
			),
		},
	}

	var commands []*cobra.Command

	for _, action := range actions {
		request := &compose.Request{}
		options := &composeOptions{}
		name, _, _ := strings.Cut(action.use, " ")

		var targets func(project.Effective) []string

		if name != "down" && name != "config" {
			targets = composeTargets
		}

		commands = append(commands, app.command(spec{
			use:         action.use,
			short:       action.short,
			long:        action.long + "\n\n" + composeEnvironmentHelp,
			example:     action.example,
			args:        action.args,
			passthrough: action.passthrough,
			targets:     targets,
			plan:        true,
			flags: func(flags *pflag.FlagSet) {
				if action.flags != nil {
					action.flags(flags, request, options)
				}
			},
			runConfig: func(cmd *cobra.Command, args []string, config project.Effective) error {
				if err := composeEnvironment(cmd, config); err != nil {
					return err
				}

				request.Action = name

				if name == "logs" {
					follow, err := app.follows(cmd, options.follow)

					if err != nil {
						return err
					}

					request.NoFollow = !follow
				}

				if action.build != nil {
					action.build(request, args)
				}

				return app.runComposeCommand(cmd, config, *request, *options)
			},
		}))
	}

	commands = append(commands, app.composeSecretsCommand())
	commands = append(commands, app.composeSuggestCommand())
	commands = append(commands, app.composeListCommand(), app.composePruneCommand())

	cmd := app.group(
		"compose",
		"Run Docker Compose from taito.yaml, locally or on a server",
		commands...)
	cmd.Long = "Service indexes start at zero."

	return cmd
}

// composeOptions are the options of the compose commands that are not
// part of a compose.Request.
type composeOptions struct {
	// yes confirms a change on a server without asking; local commands
	// never ask.
	yes bool
	// prod sets the dockerfile variable to Dockerfile.build.
	prod bool
	// follow tells whether logs follows new lines.
	follow followOptions
}

// followOptions are the options of a logs command that tell whether it
// follows new lines.
type followOptions struct{ follow, noFollow bool }

func (options *followOptions) flags(flags *pflag.FlagSet) {
	flags.BoolVar(&options.follow, "follow", false,
		"follow new lines until Ctrl-C; the default, unless an AI agent runs the command")
	flags.BoolVar(&options.noFollow, "no-follow", false, "print the past lines and exit")
}

// followHelp is the part of the help of a logs command on following.
const followHelp = "--no-follow stops after the past lines. An AI agent gets the past lines only, as a command\n" +
	"that follows never ends: --follow follows for it too."

// follows tells whether a logs command follows new lines: it does unless
// --no-follow says otherwise, or an AI agent runs it without --follow,
// which is told once on stderr.
func (app *App) follows(cmd *cobra.Command, options followOptions) (bool, error) {
	switch {
	case options.follow && options.noFollow:
		return false, usageErrorf(cmd, "--follow and --no-follow exclude each other")
	case options.noFollow:
		return false, nil
	case options.follow:
		return true, nil
	}

	if agent, _ := agentDetected(environ()); !agent {
		return true, nil
	}

	if !app.plan {
		writeNote(
			app.Stderr,
			ui.Muted,
			"Printing the past lines only, as an AI agent runs the command; --follow follows new ones.",
		)
	}

	return false, nil
}

// runComposeCommand plans request, a request of the compose commands, and
// prints the plan, or asks for confirmation on a server where the request
// changes containers, runs the checks of composePrepare and runs it.
func (app *App) runComposeCommand(
	cmd *cobra.Command,
	config project.Effective,
	request compose.Request,
	options composeOptions,
) error {
	// A service that the git worktrees share runs in the shared stack: a
	// command for it goes there.
	sharedChange := ""

	if request.Service != "" &&
		ops.SharedService(config, ops.ComposeService(config, request.Service)) {
		if shared, ok := ops.SharedConfig(config); ok {
			config = shared

			// The other worktrees lose the service while it is stopped,
			// and get the one that this worktree defines.
			sharedChange = map[string]string{
				"stop": "Stop", "restart": "Restart", "clean": "Recreate", "down": "Remove",
			}[request.Action]
		}
	}

	target, err := ops.ComposeProject(config)

	if err != nil {
		return err
	}

	request.Project = target
	// The question names the target as given.
	asked := request

	if request.Service != "" {
		request.Service = ops.ComposeService(config, request.Service)
	}

	variables := ops.ComposeEnvironment(config)

	if options.prod {
		variables.Production()
	}

	request.Variables, request.Inherited = variables.Shown, variables.Inherited

	commands, err := request.Plan(process.Interactive(app.Stdout))

	if err != nil {
		return err
	}

	// The stack that the git worktrees share starts before that of the
	// worktree, which needs its network and its databases.
	if request.Service == "" && (request.Action == "start" || request.Action == "restart") {
		prepare, err := ops.SharedPrepare(config)

		if err != nil {
			return err
		}

		commands = append(prepare, commands...)
	}

	preflights := []ops.ComposePreflight{ops.NewComposePreflight(config, request)}

	if app.plan {
		plan := newProcessPlan(config, app.planToolsImage(commands), commands)
		plan.Registry = composeRegistryNote(preflights)

		return app.writePlan(plan)
	}

	if !options.yes && sharedChange != "" {
		if err := app.confirmChange(cmd, fmt.Sprintf(
			"%s the service %s, which every git worktree of the repository uses",
			sharedChange, asked.Service,
		)); err != nil {
			return err
		}
	}

	if !options.yes {
		if err := app.confirmCompose(cmd, config, asked); err != nil {
			return err
		}
	}

	prepare, cleanup, err := app.composePrepare(cmd.Context(), config, commands, preflights)

	defer cleanup()

	if err != nil {
		return err
	}

	streams, hint := app.hintedStreams(commands)

	return hint(process.RunEach(cmd.Context(), app.Runner, commands, streams,
		func(index int, command *process.Command) error {
			if err := prepare(index, command); err != nil {
				return err
			}

			// The secrets of compose.services, for a command that creates
			// containers.
			return app.resolveSecretRefs(cmd.Context(), config, command)
		}))
}

// composeEnvironmentHelp ends the help of the compose commands.
const composeEnvironmentHelp = "Without --env it runs in local, on the Docker engine of this computer. With --env of an\n" +
	"environment that sets compose.host, it runs Docker Compose here against the Docker engine of that\n" +
	"server, over SSH, after checking once that ssh reaches the server without asking for anything.\n" +
	"With --env of another environment it fails, also with --plan."

// composeEnvironment refuses an environment other than local without
// compose.host: Compose runs the containers of local on this computer, and
// with the settings of another environment it would recreate the local
// containers with them.
func composeEnvironment(cmd *cobra.Command, config project.Effective) error {
	if ops.ComposeRuns(config) {
		return nil
	}

	// A pattern environment, such as pr-123, gets its settings from its
	// pattern, pr-*.
	return usageErrorf(
		cmd,
		"compose commands run in local, or in an environment with compose.host; leave out --env %s, "+
			"set environments.%s.compose.host to run Compose on a server over SSH, or use the kubernetes or cloud-run commands for %s",
		config.Environment,
		cmp.Or(config.Pattern, config.Environment),
		config.Environment,
	)
}

// confirmCompose asks before a compose command that stops, removes or
// replaces containers on a server. Local commands never ask; restart asks
// only with --clean, as it starts the containers again.
func (app *App) confirmCompose(
	cmd *cobra.Command,
	config project.Effective,
	request compose.Request,
) error {
	// What the command does to the containers, with %s for where: only a
	// command that stops, removes or replaces them is asked about.
	change := ""

	switch {
	case request.Action == "down" && request.RemoveVolumes:
		change = "Stop and remove the containers, networks and volumes of %s"
	case request.Action == "down":
		change = "Stop and remove the containers and networks of %s"
	case request.Action == "clean" && request.Build:
		change = "Rebuild and replace the container of " + request.Service + " in %s"
	case request.Action == "clean":
		change = "Replace the container of " + request.Service + " in %s"
	case request.Action == "stop" && request.Service != "":
		change = "Stop the containers of " + request.Service + " in %s"
	case request.Action == "stop":
		change = "Stop the containers of %s"
	case request.Clean:
		change = "Recreate the containers and anonymous volumes of %s"
	default:
		return nil
	}

	where := ""

	switch engine := remoteDockerEngine(os.Getenv("DOCKER_HOST")); {
	case config.Compose != nil && config.Compose.Host != "":
		where = config.Environment + " on " + config.Compose.Host
	case engine != "":
		// A local command on the engine of another computer, which the
		// shell selected: it is asked about like a server.
		where = fmt.Sprintf("%s on the Docker engine %s, which DOCKER_HOST selects",
			config.Environment, engine)
	case os.Getenv("DOCKER_HOST") == "":
		// Without DOCKER_HOST docker uses its context: that of
		// DOCKER_CONTEXT, or the one that docker context use selected.
		if engine := remoteDockerEngine(app.dockerContextHost(cmd.Context())); engine != "" {
			where = fmt.Sprintf("%s on the Docker engine %s, which the Docker context selects",
				config.Environment, engine)
		}
	}

	if where == "" {
		return nil
	}

	// The place is the last word of each: a service name is not a format.
	return app.confirmChange(cmd, strings.TrimSuffix(change, "%s")+where)
}

// dockerContextHost returns the address of the Docker engine of the
// context that docker uses, or "" when docker does not tell.
func (app *App) dockerContextHost(ctx context.Context) string {
	inspect := process.New(
		app.Dir, "docker", "context", "inspect", "--format", "{{.Endpoints.docker.Host}}",
	)

	output, err := app.Runner.Output(ctx, inspect, io.Discard)

	if err != nil {
		return ""
	}

	return strings.TrimSpace(string(output))
}

// remoteDockerEngine returns host when it is the Docker engine of another
// computer: an ssh:// address, or a tcp:// address that is not this
// computer. A socket, and an engine on a loopback address, are local.
func remoteDockerEngine(host string) string {
	address, err := url.Parse(host)

	if err != nil || host == "" {
		return ""
	}

	switch address.Scheme {
	case "ssh":
		return host
	case "tcp", "http", "https":
		name := address.Hostname()

		if ip := net.ParseIP(
			name,
		); name == "localhost" || name == "" ||
			ip != nil && ip.IsLoopback() {
			return ""
		}

		return host
	}

	return ""
}

func (app *App) cloudRunCommand() *cobra.Command {
	var (
		logs   cloudrun.LogOptions
		follow followOptions
	)

	action := func(use, short string, args cobra.PositionalArgs, example string) *cobra.Command {
		return app.command(spec{
			use:     use,
			short:   short,
			args:    args,
			example: example,
			plan:    true,
			remote:  true,
			targets: cloudRunTargets,
			flags: func(flags *pflag.FlagSet) {
				if !strings.HasPrefix(use, "logs ") {
					return
				}

				flags.DurationVar(&logs.Since, "since", 24*time.Hour,
					"how far back the past entries go, such as 30m or 2h")
				follow.flags(flags)
			},
			runConfig: func(cmd *cobra.Command, args []string, config project.Effective) error {
				target := ""

				if len(args) == 1 {
					target = args[0]
				}

				if cmd.Name() == "logs" && logs.Since <= 0 {
					return usageErrorf(cmd, "--since must be positive, such as 30m")
				}

				if cmd.Name() == "logs" {
					follows, err := app.follows(cmd, follow)

					if err != nil {
						return err
					}

					logs.Follow = follows
				}

				return app.runCloudRun(cmd, config, target, logs)
			},
		})
	}

	return app.group(
		"cloud-run",
		"Troubleshoot Cloud Run services from taito.yaml",
		described(
			"Status prints whether each service of cloudRun.targets, or one target, is ready, and its latest\n"+
				"ready revision. It changes nothing.",
			action(
				"status [TARGET]",
				"Show the readiness and revision of services",
				cobra.MaximumNArgs(1),
				examples(
					"# Show every service of cloudRun.targets",
					rootName+" cloud-run status --env dev",
					rootName+" cloud-run status --env dev web",
				),
			),
		),
		described(
			"Restart creates a new revision of a service, or of every service of cloudRun.targets, with the\n"+
				"image digest that the service serves now, so that its instances restart without a new deployment.\n"+
				"It sets the TAITO_RESTART_NONCE environment variable of the service to a new value to force the\n"+
				"revision. Every service must be ready, have one container and send all traffic to its latest\n"+
				"revision; otherwise restart fails before it changes any service. It does not ask for confirmation.\n"+
				"The next Terraform apply of the service removes the variable, which creates one more revision.",
			action(
				"restart [TARGET]",
				"Restart services by rolling out a new revision of the same image",
				cobra.MaximumNArgs(1),
				examples(
					rootName+" cloud-run restart --env dev web",
					"# Show the services that a restart of every target would change",
					rootName+" cloud-run restart --env dev --plan",
				),
			),
		),
		described(
			"Logs prints the last 400 log entries of one service, oldest first, from the last 24 hours or\n"+
				"--since, and follows new ones until Ctrl-C. It reads them from Cloud Logging with gcloud every\n"+
				"few seconds, so a new entry shows with a short delay.\n"+followHelp+"\n\n"+
				"A line has the time in UTC, the severity and the message: the text of the entry, or message or\n"+
				"msg of a structured (JSON) entry, or the whole JSON when it has neither.",
			action("logs TARGET", "Follow the logs of a service", cobra.ExactArgs(1), examples(
				rootName+" cloud-run logs --env dev web",
				"# Print the entries of the last 30 minutes and exit",
				rootName+" cloud-run logs --env dev --since 30m --no-follow web",
			)),
		),
		app.cloudRunExecute(),
		described(
			"Shell opens an SSH session to the revision that serves a service, with gcloud. The service must\n"+
				"have Cloud Run SSH enabled and serve all traffic from one second-generation, single-container\n"+
				"revision.",
			action(
				"shell TARGET",
				"Open a shell in the serving revision of a service",
				cobra.ExactArgs(1),
				examples(
					rootName+" cloud-run shell --env dev web",
				),
			),
		),
	)
}

func (app *App) cloudRunExecute() *cobra.Command {
	var (
		imageTag string
		timeout  = 30 * time.Minute
	)

	return app.command(spec{
		use:   "execute JOB",
		short: "Run a Cloud Run job and wait for it",
		long: "Execute starts an execution of a job of cloudRun.jobs, prints its log as it runs, and waits\n" +
			"until it ends. It fails when the execution fails, or does not end before --timeout; the\n" +
			"execution then keeps running. Use it for work that must run next to the database, such as\n" +
			"migrations, which are slow through a proxy from a CI runner.\n\n" +
			"Taito does not create the job: define it with Terraform, next to the service whose\n" +
			"settings it shares.\n\n" +
			"With --image-tag, execute first sets the image of the job to the image of its 'image'\n" +
			"setting with that tag, so that a migration runs in the image that is deployed next. Cloud\n" +
			"Run cannot run one execution with another image, so this changes the job itself. It does\n" +
			"not ask for confirmation.",
		example: examples(
			rootName+" cloud-run execute --env dev migrate",
			"# Migrate with the image of the commit, before deploying it",
			rootName+" cloud-run execute --env dev --image-tag \"$GITHUB_SHA\" migrate",
			"# Show the job and the image that it would get",
			rootName+" cloud-run execute --env dev --image-tag 1.4.2 --plan migrate",
		),
		args:   cobra.ExactArgs(1),
		plan:   true,
		remote: true,
		targets: targetsOf(func(config project.Effective) map[string]project.CloudRunJob {
			if config.CloudRun == nil {
				return nil
			}

			return config.CloudRun.Jobs
		}),
		flags: func(flags *pflag.FlagSet) {
			flags.StringVar(&imageTag, "image-tag", "",
				"set the image of the job to the image of its image setting with this tag")
			flags.DurationVar(&timeout, "timeout", timeout, "how long to wait for the execution")
		},
		runConfig: func(cmd *cobra.Command, args []string, config project.Effective) error {
			if timeout <= 0 {
				return usageErrorf(cmd, "--timeout must be longer than zero")
			}

			job, err := config.CloudRun.Job(args[0])

			if err != nil {
				return err
			}

			options := cloudrun.JobOptions{Timeout: timeout}

			switch {
			case imageTag == "":
			case job.Image == "":
				return fmt.Errorf(
					"set cloudRun.jobs.%s.image to the entry of images that the job runs, to pass --image-tag",
					args[0],
				)
			default:
				if options.Image, err = ops.ImageReference(
					config,
					job.Image,
					imageTag,
				); err != nil {
					return fmt.Errorf("cloudRun.jobs.%s.image: %w", args[0], err)
				}
			}

			client, err := app.providers().CloudRun(config)

			if err != nil {
				return err
			}

			if app.plan {
				return app.writeCloudRunPlan(config, "execute", args[0], cloudRunPlan{
					Project: client.Project,
					Region:  client.Region,
					Job:     job.Name,
					Image:   options.Image,
				})
			}

			return client.Execute(cmd.Context(), job.Name, options)
		},
	})
}

func (app *App) runCloudRun(
	cmd *cobra.Command,
	config project.Effective,
	target string,
	logs cloudrun.LogOptions,
) error {
	operation := cmd.Name()
	client, err := app.providers().CloudRun(config)

	if err != nil {
		return err
	}

	services, err := config.CloudRun.Services(target)

	if err != nil {
		return err
	}

	if app.plan {
		if len(services) == 0 {
			return errors.New("no Cloud Run services selected")
		}

		return app.writeCloudRunPlan(
			config,
			operation,
			target,
			cloudRunPlan{Project: client.Project, Region: client.Region, Services: services},
		)
	}

	if operation == "logs" {
		return client.Logs(cmd.Context(), services[0], logs)
	}

	return client.Run(cmd.Context(), operation, services)
}

func (app *App) kubernetesCommand() *cobra.Command {
	var status kube.StatusOptions

	workload := func(use, short string, args cobra.PositionalArgs, passthrough bool, example string) *cobra.Command {
		return app.command(spec{
			use:         use,
			short:       short,
			args:        args,
			passthrough: passthrough,
			example:     example,
			plan:        true,
			remote:      true,
			targets:     kubernetesTargets,
			flags: func(flags *pflag.FlagSet) {
				if strings.HasPrefix(use, "logs ") {
					new(followOptions).flags(flags)
				}
			},
			runConfig: func(cmd *cobra.Command, args []string, config project.Effective) error {
				return app.runKubernetes(cmd, config, args[0], args[1:])
			},
		})
	}

	return app.group(
		"kubernetes",
		"Troubleshoot Kubernetes workloads from taito.yaml",
		app.command(spec{
			use:    "status",
			short:  "Show the pods and jobs of the project",
			args:   cobra.NoArgs,
			plan:   true,
			remote: true,
			long: "Status lists the cron jobs and pods that match kubernetes.selector in the namespace of the\n" +
				"environment, with pod details and resource usage. Without kubernetes.selector it lists everything\n" +
				"in the namespace. --all adds ingresses and jobs, and nodes when there is no kubernetes.selector.\n" +
				"--all-namespaces, which requires kubernetes.selector, searches every namespace. It changes nothing.",
			example: examples(
				rootName+" kubernetes status --env dev",
				"# Include ingresses and jobs",
				rootName+" kubernetes status --env dev --all",
			),
			flags: func(flags *pflag.FlagSet) {
				flags.BoolVar(&status.All, "all", false,
					"include ingresses, jobs and, without a selector, nodes")
				flags.BoolVar(&status.AllNamespaces, "all-namespaces", false,
					"search every namespace")
			},
			runConfig: func(cmd *cobra.Command, _ []string, config project.Effective) error {
				return app.kubernetesStatus(cmd, config, status)
			},
		}),
		described(
			"Exec runs a command in a pod of a target with kubectl exec, in the container of the target.\n"+
				podIndexHelp,
			workload(
				"exec TARGET [INDEX] COMMAND [ARG ...]",
				"Run a command in a pod",
				cobra.MinimumNArgs(2),
				true,
				examples(
					rootName+" kubernetes exec --env dev web printenv",
					"# Run in the second pod of the target",
					rootName+" kubernetes exec --env dev web 1 ls -la /app",
				),
			),
		),
		described(
			"Shell runs /bin/sh in a pod of a target, in the container of the target. "+podIndexHelp,
			workload(
				"shell TARGET [INDEX]",
				"Open a shell in a pod",
				cobra.RangeArgs(1, 2),
				false,
				examples(
					rootName+" kubernetes shell --env dev web",
				),
			),
		),
		described(
			"Restart deletes one pod of a target so that its controller starts a new one. It does not ask\n"+
				"for confirmation. "+podIndexHelp+" To restart every pod, roll out the controller again, for\n"+
				"example with '"+rootName+" helm upgrade'.",
			workload(
				"restart TARGET [INDEX]",
				"Delete a pod so that its controller replaces it",
				cobra.RangeArgs(1, 2),
				false,
				examples(
					rootName+" kubernetes restart --env dev web",
					rootName+" kubernetes restart --env dev web 2",
				),
			),
		),
		described(
			"Logs describes a pod of a target, then prints its last 100 log lines and follows new ones until\n"+
				"Ctrl-C. "+followHelp+" Without INDEX it picks a pod that is not running when there is one, so that a failing pod\n"+
				"is shown first. CONTAINER selects another container than the container of the target.",
			workload(
				"logs TARGET [INDEX] [CONTAINER]",
				"Describe a pod and follow its logs",
				cobra.RangeArgs(1, 3),
				false,
				examples(
					rootName+" kubernetes logs --env dev web",
					"# Follow the sidecar container of the first pod",
					rootName+" kubernetes logs --env dev web 0 sidecar",
				),
			),
		),
		described(
			"Copy-to copies a local file or directory into a pod of a target with kubectl cp. "+podIndexHelp,
			workload(
				"copy-to TARGET [INDEX] SOURCE DESTINATION",
				"Copy a local file or directory into a pod",
				cobra.RangeArgs(3, 4),
				false,
				examples(
					rootName+" kubernetes copy-to --env dev web ./seed.sql /tmp/seed.sql",
				),
			),
		),
		described(
			"Copy-from copies a file or directory of a pod of a target to a local path with kubectl cp. "+podIndexHelp,
			workload(
				"copy-from TARGET [INDEX] SOURCE DESTINATION",
				"Copy a file or directory from a pod",
				cobra.RangeArgs(3, 4),
				false,
				examples(
					rootName+" kubernetes copy-from --env dev web /tmp/report.csv ./report.csv",
				),
			),
		),
		described(
			"Forward forwards a port of 127.0.0.1 to a port of a pod of a target with kubectl port-forward,\n"+
				"until Ctrl-C. "+podIndexHelp,
			workload(
				"forward TARGET [INDEX] LOCAL:REMOTE",
				"Forward a local port to a pod",
				cobra.RangeArgs(2, 3),
				false,
				examples(
					"# Reach port 8080 of a web pod at localhost:9000",
					rootName+" kubernetes forward --env dev web 9000:8080",
				),
			),
		),
		described(
			"Show prints the Deployment, StatefulSet or DaemonSet that the controller of a target names, as\n"+
				"YAML. It changes nothing.",
			workload(
				"show TARGET",
				"Print the controller of a target as YAML",
				cobra.ExactArgs(1),
				false,
				examples(
					rootName+" kubernetes show --env dev web",
				),
			),
		),
		described(
			"Edit opens the controller of a target in your editor with kubectl edit, and applies the changes\n"+
				"when you save. The next deployment may overwrite them.",
			workload(
				"edit TARGET",
				"Edit the controller of a target",
				cobra.ExactArgs(1),
				false,
				examples(
					rootName+" kubernetes edit --env dev web",
				),
			),
		),
		described(
			"Scale sets the number of replicas of the controller of a target with kubectl scale. It does not\n"+
				"ask for confirmation. The next deployment of a chart that sets replicas changes the number again\n"+
				"with Helm 3, and fails on the conflict with Helm 4 unless the release has 'forceConflicts: true'.",
			workload(
				"scale TARGET REPLICAS",
				"Set the number of replicas of a target",
				cobra.ExactArgs(2),
				false,
				examples(
					rootName+" kubernetes scale --env dev web 3",
				),
			),
		),
		described(
			"Wait waits until the rollout of the controller of a target finishes, with kubectl rollout status,\n"+
				"and fails when it does not finish in time. Use it after a deployment, such as in CI/CD.",
			workload(
				"wait TARGET [TIMEOUT]",
				"Wait for the rollout of a target to finish",
				cobra.RangeArgs(1, 2),
				false,
				examples(
					"# Wait up to two minutes",
					rootName+" kubernetes wait --env dev web",
					rootName+" kubernetes wait --env dev web 5m",
				),
			),
		),
	)
}

// podIndexHelp tells how the Kubernetes commands pick a pod of a target.
const podIndexHelp = "Pods are numbered from 0 in name order of the running pods of the target;\n" +
	"INDEX selects one and defaults to 0."

func (app *App) kubernetesStatus(
	cmd *cobra.Command,
	config project.Effective,
	options kube.StatusOptions,
) error {
	scope, err := app.providers().Kubernetes(config)

	if err != nil {
		return err
	}

	selector := strings.TrimSpace(config.Kubernetes.Selector)

	// Without a selector the status covers the namespace of the project.
	if selector == "" && options.AllNamespaces {
		return usageErrorf(cmd, "configure kubernetes.selector to use --all-namespaces")
	}

	options.Selector, options.IncludePodDetails = selector, true

	if app.plan {
		return app.writeKubernetesPlan(config, scope, "status", "", kubePlan{
			Selector: options.Selector, All: options.All, AllNamespaces: options.AllNamespaces,
		})
	}

	return scope.Status(cmd.Context(), options)
}

// runKubernetes runs an operation on the controller or a pod of a target.
func (app *App) runKubernetes(
	cmd *cobra.Command,
	config project.Effective,
	alias string,
	rest []string,
) error {
	scope, err := app.providers().Kubernetes(config)

	if err != nil {
		return err
	}

	target, err := config.Kubernetes.Target(alias)

	if err != nil {
		return err
	}

	switch cmd.Name() {
	case "show", "edit", "scale", "wait":
		return app.runKubernetesController(cmd, config, scope, alias, target, rest)
	default:
		return app.runKubernetesPod(cmd, config, scope, alias, target, rest)
	}
}

func (app *App) runKubernetesController(
	cmd *cobra.Command,
	config project.Effective,
	scope kube.Scope,
	alias string,
	target project.KubernetesTarget,
	rest []string,
) error {
	operation := cmd.Name()

	if target.Controller == "" {
		return fmt.Errorf("configure a controller for Kubernetes target %q", alias)
	}

	step, err := scope.ControllerCommand(target.Controller, operation, rest)

	if err != nil {
		return err
	}

	if app.plan {
		return app.writeKubernetesPlan(config, scope, operation, alias, kubePlan{
			Selector: target.Selector, Controller: target.Controller, Arguments: step.Arguments,
		})
	}

	return app.Runner.Run(cmd.Context(), step, app.streams())
}

func (app *App) runKubernetesPod(
	cmd *cobra.Command,
	config project.Effective,
	scope kube.Scope,
	alias string,
	target project.KubernetesTarget,
	rest []string,
) error {
	operation := cmd.Name()
	request, err := kube.ParseOperation(operation, rest)

	if err != nil {
		return asUsageError(cmd, err)
	}

	var follow *bool

	if operation == "logs" {
		var options followOptions

		options.follow, _ = cmd.Flags().GetBool("follow")
		options.noFollow, _ = cmd.Flags().GetBool("no-follow")

		follows, err := app.follows(cmd, options)

		if err != nil {
			return err
		}

		request.NoFollow, follow = !follows, &follows
	}

	if app.plan {
		return app.writeKubernetesPlan(config, scope, operation, alias, kubePlan{
			Selector: target.Selector, Container: target.Container,
			Index: &request.Index, ExplicitIndex: request.Indexed, Arguments: request.Args,
			Follow: follow,
		})
	}

	return scope.Run(
		cmd.Context(),
		kube.Target{Name: alias, Selector: target.Selector, Container: target.Container},
		request,
		"127.0.0.1",
	)
}
