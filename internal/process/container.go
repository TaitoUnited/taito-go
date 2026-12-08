package process

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// containerTools are the programs that a Container runner runs in the
// tools image. Everything else runs on the host: Docker itself, Git, and
// the commands of tasks and of the user.
var containerTools = []string{
	"aws", "az", "cloud-sql-proxy", "gcloud", "helm", "kubectl", "kubelogin", "mysql", "mysqldump", "pg_dump",
	"pg_restore", "psql", "sqitch", "terraform",
}

// credentialDirectories are the directories of the home directory, by
// their paths in it, that the tools read sign-ins and settings from.
var credentialDirectories = []string{".aws", ".azure", ".config/gcloud", ".kube", ".ssh", ".terraform.d"}

// toolVariables are the prefixes of the environment variables of taito
// that the tools in a container get as well.
var toolVariables = []string{
	"ARM_", "AWS_", "AZURE_", "CLOUDSDK_", "GOOGLE_", "HELM_", "HTTPS_PROXY", "HTTP_PROXY", "KUBECONFIG", "KUBE_",
	"MYSQL_", "NO_PROXY", "PG", "SQITCH_", "TERM", "TF_", "TZ",
}

// Container runs the tools of the tools image in containers of it, and
// everything else with Runner. A tool gets what it has on the host:
//
//   - the project directory at its own path, and the working directory of
//     the command, so that file arguments mean the same;
//   - the user and group of taito, so that the files it writes are theirs;
//   - the home directory path as HOME, empty and writable, with the
//     directories of the cloud sign-ins, kubeconfig and SSH keys in it;
//   - the environment of the command, and the tool settings in the
//     environment of taito (see toolVariables), by name: values do not
//     show in the docker command;
//   - a terminal, when taito has one.
//
// With the host network a tool also reaches what listens on the loopback
// address of the host, such as a database that Docker Compose publishes,
// and the host reaches the ports that a tool listens on, such as those of
// kubectl port-forward. With another network it does neither, and tools
// that only listen (see Background) stay on the host.
type Container struct {
	Runner Runner
	// Image returns the tools image. It is called for each tool, so that
	// commands that run no tool need no image.
	Image func() (string, error)
	// Project returns the project directory, or "" outside a project.
	Project func() string
	// Network returns the Docker network of the tool containers, such as
	// HostNetwork, or "" for the default one of Docker.
	Network func() string
	// Enabled tells whether the tools run in the image at all; when it
	// returns false, every command runs on the host. It is asked when the
	// first tool runs. Nil means that they do.
	Enabled func() bool
	// RunOptions are extra options of docker run.
	RunOptions []string
	// Home, Environ, UID and GID default to those of taito.
	Home     string
	Environ  []string
	UID, GID int
}

// HostNetwork is the Docker network that shares the network of the host.
const HostNetwork = "host"

// ContainerTool reports whether a Container runner runs the program name
// in the tools image.
func ContainerTool(name string) bool {
	return slices.Contains(containerTools, name)
}

// NewContainer returns a Container runner for the user of taito.
func NewContainer(runner Runner, image func() (string, error), project func() string, network func() string, options []string) Container {
	home, _ := os.UserHomeDir()

	return Container{
		Runner: Use(runner), Image: image, Project: project, Network: network, RunOptions: options,
		Home: home, Environ: os.Environ(), UID: os.Getuid(), GID: os.Getgid(),
	}
}

// Active reports whether the tools run in the image.
func (container Container) Active() bool {
	return container.Enabled == nil || container.Enabled()
}

func (container Container) Run(ctx context.Context, command Command, streams IO) error {
	stdin := command.Stdin

	if stdin == nil {
		stdin = streams.Stdin
	}

	wrapped, err := container.Wrap(command, stdin != nil, IsTerminal(stdin) && IsTerminal(streams.Stdout))

	if err != nil {
		return err
	}

	return container.Runner.Run(ctx, wrapped, streams)
}

func (container Container) Output(ctx context.Context, command Command, stderr io.Writer) ([]byte, error) {
	wrapped, err := container.Wrap(command, command.Stdin != nil, false)

	if err != nil {
		return nil, err
	}

	return container.Runner.Output(ctx, wrapped, stderr)
}

// Wrap returns the docker run command that runs command in the tools
// image, or command itself when it is not a tool of the image. With input
// the container reads the input of the command, and with terminal it gets
// a terminal.
func (container Container) Wrap(command Command, input, terminal bool) (Command, error) {
	if len(command.Arguments) == 0 || !ContainerTool(command.Arguments[0]) || !container.Active() {
		return command, nil
	}

	image, err := container.Image()

	if err != nil {
		return Command{}, err
	}

	directory := command.Directory

	if directory == "" {
		if directory, err = os.Getwd(); err != nil {
			return Command{}, err
		}
	}

	args := []string{"docker", "run", "--rm"}

	if input {
		args = append(args, "--interactive")
	}

	if terminal {
		args = append(args, "--tty")
	}

	args = append(args, "--user", strconv.Itoa(container.UID)+":"+strconv.Itoa(container.GID))

	if home := container.Home; home != "" {
		// The mounts below would otherwise leave a home directory that
		// only root can write to.
		args = append(args, "--env", "HOME="+home, "--tmpfs", home+":exec,mode=1777")

		for _, name := range credentialDirectories {
			path := filepath.Join(home, filepath.FromSlash(name))

			if info, err := os.Stat(path); err == nil && info.IsDir() {
				args = append(args, "--volume", path+":"+path)
			}
		}
	}

	project := directory

	if container.Project != nil {
		if root := container.Project(); root != "" {
			project = root
		}
	}

	args = append(args, "--volume", project+":"+project)

	if relative, err := filepath.Rel(project, directory); err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		args = append(args, "--volume", directory+":"+directory)
	}

	for _, name := range container.variables(command) {
		args = append(args, "--env", name)
	}

	if network := container.network(); network != "" {
		args = append(args, "--network", network)
	}

	args = append(args, container.RunOptions...)
	args = append(args, "--workdir", directory, "--entrypoint", command.Arguments[0], image)

	wrapped := command
	wrapped.Arguments = slices.Concat(args, command.Arguments[1:])

	if wrapped.Label == "" {
		wrapped.Label = label(command.Arguments[0], command.Arguments[1:])
	}

	return wrapped, nil
}

func (container Container) network() string {
	if container.Network == nil {
		return ""
	}

	return container.Network()
}

// Background returns the command that Start runs for command: the docker
// run command when the tool containers share the network of the host, so
// that the port of a proxy or port-forward is reachable. Otherwise it is
// command itself, on the host.
func (container Container) Background(command Command) (Command, error) {
	if len(command.Arguments) == 0 || !ContainerTool(command.Arguments[0]) || !container.Active() || container.network() != HostNetwork {
		return command, nil
	}

	return container.Wrap(command, false, false)
}

// variables returns the names of the environment variables that the tool
// gets: those of command, and the tool settings of taito.
func (container Container) variables(command Command) []string {
	var names []string

	for _, entry := range container.Environ {
		name, _, _ := strings.Cut(entry, "=")

		if slices.ContainsFunc(toolVariables, func(prefix string) bool { return strings.HasPrefix(name, prefix) }) {
			names = append(names, name)
		}
	}

	for _, entry := range slices.Concat(command.Inherited, command.Environment, command.Secrets) {
		name, _, _ := strings.Cut(entry, "=")
		names = append(names, name)
	}

	slices.Sort(names)

	return slices.Compact(names)
}
