package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/TaitoUnited/taito-go/internal/compose"
	"github.com/TaitoUnited/taito-go/internal/kube"
	"github.com/TaitoUnited/taito-go/internal/ops"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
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
		flags func(flags *pflag.FlagSet, request *compose.Request)
	}

	service := func(request *compose.Request, args []string) {
		if len(args) > 0 {
			request.Service = args[0]
		}
	}
	withCommand := func(request *compose.Request, args []string) {
		request.Service, request.Command = args[0], args[1:]
	}
	projectFlags := func(flags *pflag.FlagSet, request *compose.Request) {
		flags.BoolVar(&request.Detach, "detach", false, "run containers in the background")
		flags.BoolVar(&request.Clean, "clean", false, "recreate containers, images and anonymous volumes")
	}
	index := func(flags *pflag.FlagSet, request *compose.Request) {
		flags.IntVar(&request.Index, "index", 0, "select a service replica, starting at zero")
	}

	actions := []composeAction{
		{use: "start [SERVICE]", short: "Start the project or one service", args: cobra.MaximumNArgs(1), build: service, flags: projectFlags,
			long: "Start runs docker compose up for every service, or for one, in the foreground until Ctrl-C.\n" +
				"--detach runs the containers in the background instead. --clean first rebuilds the images and\n" +
				"recreates the containers and their anonymous volumes, and removes containers of services that\n" +
				"the Compose files no longer define.",
			example: examples(
				"taito compose start",
				"# Start in the background after removing old containers and images",
				"taito compose start --detach --clean",
				"taito compose start server",
			)},
		{use: "restart [SERVICE]", short: "Restart the project or one service", args: cobra.MaximumNArgs(1), build: service, flags: projectFlags,
			long: "Restart stops every service, or one, and starts it again with docker compose up. It takes the\n" +
				"options of 'taito compose start'.",
			example: examples(
				"taito compose restart",
				"taito compose restart server",
			)},
		{use: "stop [SERVICE]", short: "Stop the project or one service", args: cobra.MaximumNArgs(1), build: service,
			long: "Stop stops the containers of every service, or of one, without removing them. To remove the\n" +
				"containers too, use 'taito compose down'.",
			example: examples(
				"taito compose stop",
				"taito compose stop worker",
			)},
		{use: "status [SERVICE]", short: "List the containers of the project", args: cobra.MaximumNArgs(1), build: service,
			long: "Status lists the containers of every service, or of one, with their state and ports, as docker\n" +
				"compose ps prints them.",
			example: examples(
				"taito compose status",
				"taito compose status server",
			)},
		{use: "recreate SERVICE", short: "Rebuild the image of a service and replace its container", args: cobra.ExactArgs(1),
			long: "Recreate stops and removes the container of one service, rebuilds its image, and starts a new\n" +
				"container. Use it after changing the Dockerfile or the dependencies of a service.",
			build: func(request *compose.Request, args []string) {
				request.Action, request.Service = "clean", args[0]
			}, example: examples(
				"# Rebuild the image of server and replace its container",
				"taito compose recreate server",
			)},
		{use: "exec SERVICE COMMAND [ARG ...]", short: "Run a command in a running container", args: cobra.MinimumNArgs(2), passthrough: true, build: withCommand, flags: index,
			long: "Exec runs a command in the running container of a service with docker compose exec. The service\n" +
				"must be running; to run a command in a new container, use 'taito compose run'.",
			example: examples(
				"taito compose exec server npm test",
				"# Run in the second replica; put options before SERVICE",
				"taito compose exec --index 1 server env",
			)},
		{use: "run SERVICE COMMAND [ARG ...]", short: "Run a command in a new container", args: cobra.MinimumNArgs(2), passthrough: true, build: withCommand,
			long: "Run starts a new container of a service with COMMAND as its entrypoint, without starting the\n" +
				"services it depends on, and removes the container when the command exits. Use it for one-off\n" +
				"commands when the service is not running.",
			example: examples(
				"taito compose run server npm run migrate",
			)},
		{use: "shell SERVICE", short: "Open a shell in a running container", args: cobra.ExactArgs(1), flags: index,
			long: "Shell runs /bin/sh in the running container of a service. Exit the shell to return.",
			build: func(request *compose.Request, args []string) {
				request.Action, request.Service, request.Command = "exec", args[0], []string{"/bin/sh"}
			}, example: examples(
				"taito compose shell server",
			)},
		{use: "logs SERVICE", short: "Follow the logs of a service", args: cobra.ExactArgs(1), build: service, flags: index,
			long: "Logs prints the last 400 log lines of a service and follows new ones until Ctrl-C.",
			example: examples(
				"taito compose logs server",
				"taito compose logs --index 1 server",
			)},
		{use: "copy-to SERVICE SOURCE DESTINATION", short: "Copy a local file or directory into a container", args: cobra.ExactArgs(3), build: withCommand, flags: index,
			long: "Copy-to copies a local file or directory into the container of a service with docker compose cp.",
			example: examples(
				"taito compose copy-to server ./fixtures /tmp/fixtures",
			)},
		{use: "copy-from SERVICE SOURCE DESTINATION", short: "Copy a file or directory from a container", args: cobra.ExactArgs(3), build: withCommand, flags: index,
			long: "Copy-from copies a file or directory of the container of a service to a local path with docker\n" +
				"compose cp.",
			example: examples(
				"taito compose copy-from server /app/coverage ./coverage",
			)},
		{use: "down", short: "Stop and remove the containers of the project", args: cobra.NoArgs,
			long: "Down stops and removes the containers and networks of the project with docker compose down.\n" +
				"Volumes, such as local database data, are kept unless --volumes is given.",
			flags: func(flags *pflag.FlagSet, request *compose.Request) {
				flags.BoolVar(&request.RemoveVolumes, "volumes", false, "also remove volumes")
			}, example: examples(
				"taito compose down",
				"# Also remove volumes, such as local database data",
				"taito compose down --volumes",
			)},
	}

	var commands []*cobra.Command

	for _, action := range actions {
		request := &compose.Request{}
		name, _, _ := strings.Cut(action.use, " ")

		var targets func(project.Effective) []string

		if name != "down" {
			targets = composeTargets
		}

		commands = append(commands, app.command(spec{
			use: action.use, short: action.short, long: action.long + "\n\n" + composeLocalHelp, example: action.example, args: action.args,
			passthrough: action.passthrough,
			targets:     targets,
			flags: func(flags *pflag.FlagSet) {
				if action.flags != nil {
					action.flags(flags, request)
				}
			},
			steps: func(cmd *cobra.Command, args []string, config project.Effective) ([]process.Command, error) {
				if err := composeLocalOnly(cmd, config); err != nil {
					return nil, err
				}

				request.Action = name

				if action.build != nil {
					action.build(request, args)
				}

				return app.composeSteps(config, *request)
			},
		}))
	}

	cmd := app.group("compose", "Run Docker Compose directly from taito.yaml", commands...)
	cmd.Long = "Service indexes start at zero."

	return cmd
}

// composeLocalHelp ends the help of the compose commands.
const composeLocalHelp = "It runs in local only, the base settings with the overrides of environments.local: with --env\n" +
	"of another environment it fails, also with --plan. For the containers of a remote environment, use\n" +
	"the kubernetes or cloud-run commands."

// composeLocalOnly refuses an environment other than local: Compose runs
// the containers of the local project on this computer, as in Taito CLI
// 1.x, where only local had the docker-compose plugin. With the settings of
// another environment the commands would recreate the local containers
// with them.
func composeLocalOnly(cmd *cobra.Command, config project.Effective) error {
	if config.Environment == project.LocalEnvironment {
		return nil
	}

	return usageErrorf(cmd, "compose commands run in local only; leave out --env %s, or use the kubernetes or cloud-run commands for %s",
		config.Environment, config.Environment)
}

func (app *App) composeSteps(config project.Effective, request compose.Request) ([]process.Command, error) {
	if config.Compose == nil {
		return nil, fmt.Errorf("configure compose in %s to use the host Compose commands", config.Path)
	}

	request.Project = compose.Project{
		Directory: config.Directory, Name: config.Compose.ProjectName, Files: config.Compose.Files,
	}

	if service, found := config.Compose.Targets[request.Service]; found {
		request.Service = service
	}

	// Compose files of 1.x projects read the settings of the project, such
	// as ${taito_env} and ${db_database_name}, on every command.
	file, err := app.load()

	if err != nil {
		return nil, err
	}

	variables, err := ops.LegacyComposeVariables(config, file.Environments())

	if err != nil {
		return nil, err
	}

	request.Variables, request.Inherited = variables.Shown, variables.Inherited

	return request.Plan(process.Interactive(app.Stdout))
}

func (app *App) cloudRunCommand() *cobra.Command {
	action := func(use, short string, args cobra.PositionalArgs, example string) *cobra.Command {
		return app.command(spec{
			use: use, short: short, args: args, example: example, plan: true, remote: true, targets: cloudRunTargets,
			runConfig: func(cmd *cobra.Command, args []string, config project.Effective) error {
				target := ""

				if len(args) == 1 {
					target = args[0]
				}

				return app.runCloudRun(cmd, config, target)
			},
		})
	}

	return app.group("cloud-run", "Troubleshoot Cloud Run services from taito.yaml",
		described("Status prints whether each service of cloudRun.targets, or one target, is ready, and its latest\n"+
			"ready revision. It changes nothing.",
			action("status [TARGET]", "Show the readiness and revision of services", cobra.MaximumNArgs(1), examples(
				"# Show every service of cloudRun.targets",
				"taito cloud-run status --env dev",
				"taito cloud-run status --env dev web",
			))),
		described("Restart creates a new revision of a service, or of every service of cloudRun.targets, with the\n"+
			"image digest that the service serves now, so that its instances restart without a new deployment.\n"+
			"It sets the TAITO_RESTART_NONCE environment variable of the service to a new value to force the\n"+
			"revision. Every service must be ready, have one container and send all traffic to its latest\n"+
			"revision; otherwise restart fails before it changes any service. It does not ask for confirmation.",
			action("restart [TARGET]", "Restart services by rolling out a new revision of the same image", cobra.MaximumNArgs(1), examples(
				"taito cloud-run restart --env dev web",
				"# Show the services that a restart of every target would change",
				"taito cloud-run restart --env dev --plan",
			))),
		described("Logs follows the logs of one service with gcloud until Ctrl-C.",
			action("logs TARGET", "Follow the logs of a service", cobra.ExactArgs(1), examples(
				"taito cloud-run logs --env dev web",
			))),
		described("Shell opens an SSH session to the revision that serves a service, with gcloud. The service must\n"+
			"have Cloud Run SSH enabled and serve all traffic from one second-generation, single-container\n"+
			"revision.",
			action("shell TARGET", "Open a shell in the serving revision of a service", cobra.ExactArgs(1), examples(
				"taito cloud-run shell --env dev web",
			))),
	)
}

func (app *App) runCloudRun(cmd *cobra.Command, config project.Effective, target string) error {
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

		return app.writeCloudRunPlan(config, operation, target, cloudRunPlan{Project: client.Project, Region: client.Region, Services: services})
	}

	return client.Run(cmd.Context(), operation, services)
}

func (app *App) kubernetesCommand() *cobra.Command {
	var status kube.StatusOptions

	workload := func(use, short string, args cobra.PositionalArgs, passthrough bool, example string) *cobra.Command {
		return app.command(spec{
			use: use, short: short, args: args, passthrough: passthrough, example: example, plan: true, remote: true, targets: kubernetesTargets,
			runConfig: func(cmd *cobra.Command, args []string, config project.Effective) error {
				return app.runKubernetes(cmd, config, args[0], args[1:])
			},
		})
	}

	return app.group("kubernetes", "Troubleshoot Kubernetes workloads from taito.yaml",
		app.command(spec{
			use: "status", short: "Show the pods and jobs of the project", args: cobra.NoArgs, plan: true, remote: true,
			long: "Status lists the cron jobs and pods that match kubernetes.selector in the namespace of the\n" +
				"environment, with pod details and resource usage. Without kubernetes.selector it lists everything\n" +
				"in the namespace. --all adds ingresses and jobs, and nodes when there is no kubernetes.selector.\n" +
				"--all-namespaces, which requires kubernetes.selector, searches every namespace. It changes nothing.",
			example: examples(
				"taito kubernetes status --env dev",
				"# Include ingresses and jobs",
				"taito kubernetes status --env dev --all",
			),
			flags: func(flags *pflag.FlagSet) {
				flags.BoolVar(&status.All, "all", false, "include ingresses, jobs and, without a selector, nodes")
				flags.BoolVar(&status.AllNamespaces, "all-namespaces", false, "search every namespace")
			},
			runConfig: func(cmd *cobra.Command, _ []string, config project.Effective) error {
				return app.kubernetesStatus(cmd, config, status)
			},
		}),
		described("Exec runs a command in a pod of a target with kubectl exec, in the container of the target.\n"+
			podIndexHelp,
			workload("exec TARGET [INDEX] COMMAND [ARG ...]", "Run a command in a pod", cobra.MinimumNArgs(2), true, examples(
				"taito kubernetes exec --env dev web printenv",
				"# Run in the second pod of the target",
				"taito kubernetes exec --env dev web 1 ls -la /app",
			))),
		described("Shell runs /bin/sh in a pod of a target, in the container of the target. "+podIndexHelp,
			workload("shell TARGET [INDEX]", "Open a shell in a pod", cobra.RangeArgs(1, 2), false, examples(
				"taito kubernetes shell --env dev web",
			))),
		described("Restart deletes one pod of a target so that its controller starts a new one. It does not ask\n"+
			"for confirmation. "+podIndexHelp+" To restart every pod, roll out the controller again, for\n"+
			"example with 'taito helm upgrade'.",
			workload("restart TARGET [INDEX]", "Delete a pod so that its controller replaces it", cobra.RangeArgs(1, 2), false, examples(
				"taito kubernetes restart --env dev web",
				"taito kubernetes restart --env dev web 2",
			))),
		described("Logs describes a pod of a target, then prints its last 100 log lines and follows new ones until\n"+
			"Ctrl-C. Without INDEX it picks a pod that is not running when there is one, so that a failing pod\n"+
			"is shown first. CONTAINER selects another container than the container of the target.",
			workload("logs TARGET [INDEX] [CONTAINER]", "Describe a pod and follow its logs", cobra.RangeArgs(1, 3), false, examples(
				"taito kubernetes logs --env dev web",
				"# Follow the sidecar container of the first pod",
				"taito kubernetes logs --env dev web 0 sidecar",
			))),
		described("Copy-to copies a local file or directory into a pod of a target with kubectl cp. "+podIndexHelp,
			workload("copy-to TARGET [INDEX] SOURCE DESTINATION", "Copy a local file or directory into a pod", cobra.RangeArgs(3, 4), false, examples(
				"taito kubernetes copy-to --env dev web ./seed.sql /tmp/seed.sql",
			))),
		described("Copy-from copies a file or directory of a pod of a target to a local path with kubectl cp. "+podIndexHelp,
			workload("copy-from TARGET [INDEX] SOURCE DESTINATION", "Copy a file or directory from a pod", cobra.RangeArgs(3, 4), false, examples(
				"taito kubernetes copy-from --env dev web /tmp/report.csv ./report.csv",
			))),
		described("Forward forwards a port of 127.0.0.1 to a port of a pod of a target with kubectl port-forward,\n"+
			"until Ctrl-C. "+podIndexHelp,
			workload("forward TARGET [INDEX] LOCAL:REMOTE", "Forward a local port to a pod", cobra.RangeArgs(2, 3), false, examples(
				"# Reach port 8080 of a web pod at localhost:9000",
				"taito kubernetes forward --env dev web 9000:8080",
			))),
		described("Show prints the Deployment, StatefulSet or DaemonSet that the controller of a target names, as\n"+
			"YAML. It changes nothing.",
			workload("show TARGET", "Print the controller of a target as YAML", cobra.ExactArgs(1), false, examples(
				"taito kubernetes show --env dev web",
			))),
		described("Edit opens the controller of a target in your editor with kubectl edit, and applies the changes\n"+
			"when you save. The next deployment may overwrite them.",
			workload("edit TARGET", "Edit the controller of a target", cobra.ExactArgs(1), false, examples(
				"taito kubernetes edit --env dev web",
			))),
		described("Scale sets the number of replicas of the controller of a target with kubectl scale. It does not\n"+
			"ask for confirmation. The next deployment of a chart that sets replicas changes the number again\n"+
			"with Helm 3, and fails on the conflict with Helm 4 unless the release has 'forceConflicts: true'.",
			workload("scale TARGET REPLICAS", "Set the number of replicas of a target", cobra.ExactArgs(2), false, examples(
				"taito kubernetes scale --env dev web 3",
			))),
		described("Wait waits until the rollout of the controller of a target finishes, with kubectl rollout status,\n"+
			"and fails when it does not finish in time. Use it after a deployment, such as in CI/CD.",
			workload("wait TARGET [TIMEOUT]", "Wait for the rollout of a target to finish", cobra.RangeArgs(1, 2), false, examples(
				"# Wait up to two minutes",
				"taito kubernetes wait --env dev web",
				"taito kubernetes wait --env dev web 5m",
			))),
	)
}

// podIndexHelp tells how the Kubernetes commands pick a pod of a target.
const podIndexHelp = "Pods are numbered from 0 in name order of the running pods of the target;\n" +
	"INDEX selects one and defaults to 0."

func (app *App) kubernetesStatus(cmd *cobra.Command, config project.Effective, options kube.StatusOptions) error {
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
func (app *App) runKubernetes(cmd *cobra.Command, config project.Effective, alias string, rest []string) error {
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

func (app *App) runKubernetesController(cmd *cobra.Command, config project.Effective, scope kube.Scope, alias string, target project.KubernetesTarget, rest []string) error {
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

func (app *App) runKubernetesPod(cmd *cobra.Command, config project.Effective, scope kube.Scope, alias string, target project.KubernetesTarget, rest []string) error {
	operation := cmd.Name()
	request, err := kube.ParseOperation(operation, rest)

	if err != nil {
		return asUsageError(cmd, err)
	}

	if app.plan {
		return app.writeKubernetesPlan(config, scope, operation, alias, kubePlan{
			Selector: target.Selector, Container: target.Container,
			Index: &request.Index, ExplicitIndex: request.Indexed, Arguments: request.Args,
		})
	}

	return scope.Run(cmd.Context(), kube.Target{Name: alias, Selector: target.Selector, Container: target.Container}, request, "127.0.0.1")
}
