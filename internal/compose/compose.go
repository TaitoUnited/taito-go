package compose

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/workload"
)

type Project struct {
	Directory string
	Name      string
	Files     []string
	// Host is the Docker engine of a server, or nil for that of this
	// computer: the one of DOCKER_HOST or the Docker context.
	Host *Host
	// Generated are Compose files that Taito writes for the time a command
	// runs, and passes after Files.
	Generated []process.File
	// SecretRefs are NAME=SECRET entries: variables that the generated
	// files read, with the secrets whose values they hold. The commands
	// that create containers get them; see process.Command.SecretRefs.
	SecretRefs []string
}

// DockerEndpointVariables are the variables of the Docker CLI that select
// its engine or configure TLS to it. A docker call with the --host of a
// server gets none of them: --host already wins over DOCKER_HOST and
// DOCKER_CONTEXT, but DOCKER_TLS_VERIFY, with any value but an empty one,
// and DOCKER_TLS make docker read the certificates of DOCKER_CERT_PATH or
// ~/.docker, and fail without them, also for an ssh:// host.
var DockerEndpointVariables = []string{
	"DOCKER_HOST",
	"DOCKER_CONTEXT",
	"DOCKER_TLS",
	"DOCKER_TLS_VERIFY",
	"DOCKER_CERT_PATH",
}

// Remote reports whether the project runs on the Docker engine of a
// server.
func (project Project) Remote() bool { return project.Host != nil }

// Request contains the already selected project and service.
type Request struct {
	Project Project
	Action  string
	Service string
	// Services are the services of the deploy action; none means every
	// service.
	Services []string
	Index    int
	Command  []string
	// NoFollow ends the logs action after the past lines.
	NoFollow      bool
	Clean         bool
	Detach        bool
	RemoveVolumes bool
	KeepContainer bool
	// Build builds the images before the containers start. Without it,
	// Compose on this computer builds the images that are missing, and
	// Clean and the clean of a service rebuild them; on a server Taito
	// passes --no-build, so that the server only runs images from their
	// registry, as a deployment does.
	Build      bool
	Dockerfile string
	// Variables are NAME=value entries that Compose gets in its
	// environment, which plans print, such as taito_env.
	Variables []string
	// Inherited are NAME=value entries that Compose gets in its
	// environment without plans printing them, such as the settings of
	// taito.yaml.
	Inherited []string
	Runner    process.Runner
	Streams   process.IO
}

func (request Request) validate() error {
	switch request.Action {
	case "start", "stop", "restart", "status", "down", "clean", "config":
	case "deploy", "background":
		for _, service := range request.Services {
			if service == "" || strings.HasPrefix(service, "-") ||
				strings.ContainsRune(service, 0) {
				return fmt.Errorf("invalid Compose service %q", service)
			}
		}
	case "exec", "run", "logs", "copy-to", "copy-from":
		if request.Service == "" {
			return fmt.Errorf("a target is required for Compose %s", request.Action)
		}

		if request.Index < 0 || request.Index >= math.MaxInt32 ||
			(request.Action == "exec" || request.Action == "run") && len(request.Command) == 0 ||
			request.Action == "logs" && len(request.Command) != 0 {
			return fmt.Errorf("invalid arguments for Compose %s", request.Action)
		}

		if request.Action == "copy-to" || request.Action == "copy-from" {
			if err := workload.ValidateCopyPaths(request.Command); err != nil {
				return err
			}
		}
	default:
		return fmt.Errorf("unknown Compose action %q", request.Action)
	}

	if strings.HasPrefix(request.Service, "-") || strings.ContainsRune(request.Service, 0) {
		return fmt.Errorf("invalid Compose service %q", request.Service)
	}

	if (request.Clean || request.Detach) && request.Service != "" {
		return errors.New("clean and detach apply to a Compose project, not a single service")
	}

	return nil
}

func (request Request) Plan(terminal bool) ([]process.Command, error) {
	if err := request.validate(); err != nil {
		return nil, err
	}

	compose := process.Tool{
		Name: "docker", Args: []string{"compose"}, Directory: request.Project.Directory,
		Environment: slices.Clone(request.Variables), Inherited: request.Inherited,
	}

	// The host of the environment wins over DOCKER_HOST and the Docker
	// context of the shell: --host comes before them all. The TLS settings
	// of the shell would still apply to it, and make docker fail before it
	// connects, so the call gets none of DockerEndpointVariables.
	if request.Project.Remote() {
		compose.Args = []string{"--host", request.Project.Host.URL, "compose"}
		compose.Unset = DockerEndpointVariables
		compose.Inherited = slices.DeleteFunc(
			slices.Clone(compose.Inherited),
			func(entry string) bool {
				name, _, _ := strings.Cut(entry, "=")
				return slices.Contains(DockerEndpointVariables, name)
			},
		)
	}

	if request.Project.Name != "" {
		compose.Args = append(compose.Args, "--project-name", request.Project.Name)
	}

	for _, file := range request.Project.Files {
		if request.Project.Directory != "" && !filepath.IsAbs(file) {
			file = filepath.Join(request.Project.Directory, file)
		}

		compose.Args = append(compose.Args, "-f", file)
	}

	for _, file := range request.Project.Generated {
		compose.Args = append(compose.Args, "-f", file.Path)
	}

	if request.Dockerfile != "" {
		compose.Environment = append(compose.Environment, "dockerfile="+request.Dockerfile)
	}

	invocation := func(args ...string) process.Command {
		command := compose.Command(args...)
		command.Label = "docker compose " + args[0]
		command.Files = slices.Clone(request.Project.Generated)

		if NeedsSecrets(args[0]) {
			command.SecretRefs = slices.Clone(request.Project.SecretRefs)
		}

		return command
	}

	switch request.Action {
	case "start":
		if request.Service != "" {
			return []process.Command{invocation("start", request.Service)}, nil
		}

		return []process.Command{invocation(request.upArgs()...)}, nil
	case "stop":
		if request.Service != "" {
			return []process.Command{invocation("stop", request.Service)}, nil
		}

		return []process.Command{invocation("stop")}, nil
	case "status":
		if request.Service != "" {
			return []process.Command{invocation("ps", "--", request.Service)}, nil
		}

		return []process.Command{invocation("ps")}, nil
	case "config":
		return []process.Command{invocation("config")}, nil
	case "deploy":
		// The images come from their registry: the server builds nothing.
		services := request.Services

		if len(services) > 0 {
			services = append([]string{"--"}, services...)
		}

		return []process.Command{
			invocation(append([]string{"pull"}, services...)...),
			invocation(
				append(
					[]string{"up", "--detach", "--remove-orphans", "--no-build"},
					services...)...),
		}, nil
	case "background":
		// The services run in the background, and the call returns once
		// they run, or are healthy when they have a health check.
		return []process.Command{invocation(
			append([]string{"up", "--detach", "--wait", "--"}, request.Services...)...,
		)}, nil
	case "down":
		if request.RemoveVolumes {
			return []process.Command{invocation("down", "--volumes")}, nil
		}

		return []process.Command{invocation("down")}, nil
	case "clean":
		if request.Service == "" {
			return []process.Command{
				invocation("down", "--rmi", "local", "--volumes", "--remove-orphans"),
			}, nil
		}

		return []process.Command{
			invocation("stop", request.Service),
			invocation("rm", "--force", request.Service),
			invocation(
				"up",
				"--force-recreate",
				request.buildOption(true),
				"--no-start",
				request.Service,
			),
			invocation("start", request.Service),
		}, nil
	case "run":
		args := []string{"run", "--no-deps"}

		if !request.KeepContainer {
			args = append(args, "--rm")
		}

		if !terminal {
			args = append(args, "-T")
		}

		// Compose parses --entrypoint as a shell word list.
		args = append(
			args,
			"--entrypoint",
			process.Quote(request.Command[0]),
			"--",
			request.Service,
		)

		return []process.Command{invocation(append(args, request.Command[1:]...)...)}, nil
	case "exec":
		args := []string{"exec", "--index", strconv.Itoa(request.Index + 1)}

		if !terminal {
			args = append(args, "-T")
		}

		args = append(args, "--", request.Service)

		return []process.Command{invocation(append(args, request.Command...)...)}, nil
	case "copy-to", "copy-from":
		paths, err := workload.ContainerCopyArgs(
			request.Action,
			request.Service,
			request.Command,
			false,
		)

		if err != nil {
			return nil, err
		}

		args := []string{"cp", "--index", strconv.Itoa(request.Index + 1), "--"}

		return []process.Command{invocation(append(args, paths...)...)}, nil
	case "logs":
		args := []string{"logs", "--follow", "--tail", "400"}

		if request.NoFollow {
			args = []string{"logs", "--tail", "400"}
		}

		args = append(args, "--index", strconv.Itoa(request.Index+1), "--", request.Service)

		return []process.Command{invocation(args...)}, nil
	case "restart":
		if request.Service != "" {
			return []process.Command{invocation("restart", request.Service)}, nil
		}

		return []process.Command{invocation("stop"), invocation(request.upArgs()...)}, nil
	}

	return nil, fmt.Errorf("unknown Compose action %q", request.Action)
}

func (request Request) upArgs() []string {
	args := []string{"up"}

	if request.Clean {
		args = append(args, "--force-recreate")
	}

	if option := request.buildOption(request.Clean); option != "" {
		args = append(args, option)
	}

	if request.Clean {
		args = append(args, "--remove-orphans", "--renew-anon-volumes")
	}

	// On a server the containers always run in the background: in the
	// foreground, Compose would stop them when the SSH connection or the
	// terminal closes.
	if request.Detach || request.Project.Remote() {
		args = append(args, "--detach")
	}

	return args
}

// buildOption returns the build option of up: --build with Build, or
// when rebuild asks for it on this computer, --no-build on a server
// otherwise, and nothing on this computer, where Compose builds the
// images that are missing.
func (request Request) buildOption(rebuild bool) string {
	switch {
	case request.Build || rebuild && !request.Project.Remote():
		return "--build"
	case request.Project.Remote():
		return "--no-build"
	}

	return ""
}

// NeedsSecrets tells whether a docker compose command needs the values of
// the secrets of the services: up and run, which create containers, and
// start, since Compose writes a secret from a variable into the container
// each time that it starts it. The others, such as restart, exec and
// logs, use the containers as they are.
func NeedsSecrets(subcommand string) bool {
	return subcommand == "up" || subcommand == "run" || subcommand == "start"
}

// Check returns the command that interpolates the Compose files with the
// environment of the request without running anything, docker compose
// config --quiet, for the actions that create containers: Compose prints
// a warning on stderr for each variable that is not set, which
// UnsetVariables reads. ok is false for the other actions.
func (request Request) Check() (command process.Command, ok bool) {
	switch {
	case request.Action == "deploy" || request.Action == "clean" || request.Action == "run":
	case (request.Action == "start" || request.Action == "restart") && request.Service == "":
	default:
		return process.Command{}, false
	}

	check := request
	check.Action, check.Service, check.Services, check.Command, check.Clean, check.Detach = "status", "", nil, nil, false, false

	plan, err := check.Plan(false)

	if err != nil || len(plan) != 1 {
		return process.Command{}, false
	}

	command = plan[0]
	command.Arguments = append(command.Arguments[:len(command.Arguments)-1], "config", "--quiet")
	command.Label = "docker compose config"

	return command, true
}

// unsetVariable matches the warning of Docker Compose about a variable
// that is not set, in its plain and its logfmt form:
// The "NAME" variable is not set. Defaulting to a blank string.
var unsetVariable = regexp.MustCompile(`The \\?"([a-zA-Z_][a-zA-Z0-9_]*)\\?" variable is not set`)

// UnsetVariables returns the sorted names of the variables that Docker
// Compose warned about in stderr, the output of Check.
func UnsetVariables(stderr []byte) []string {
	var names []string

	for _, match := range unsetVariable.FindAllSubmatch(stderr, -1) {
		names = append(names, string(match[1]))
	}

	slices.Sort(names)

	return slices.Compact(names)
}

// Run runs the plan of the request with its streams.
func (request Request) Run(ctx context.Context) error {
	plan, err := request.Plan(process.Interactive(request.Streams.Stdout))

	if err != nil {
		return err
	}

	return process.RunAll(ctx, request.Runner, plan, request.Streams)
}
