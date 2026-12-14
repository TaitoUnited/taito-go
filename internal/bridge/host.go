package bridge

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/term"

	"github.com/TaitoUnited/taito-go/internal/admin"
	"github.com/TaitoUnited/taito-go/internal/bridge/address"
	"github.com/TaitoUnited/taito-go/internal/cliname"
	"github.com/TaitoUnited/taito-go/internal/extension"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/prompt"
)

const defaultImage = "ghcr.io/taitounited/taito-cli:cli"

// host runs a compatibility command from the host in the Taito tools
// container. It reads the host configuration, prepares the mounts and the
// host request queues, and starts Docker.
type host struct {
	ctx     context.Context
	runner  process.Runner
	streams process.IO
	// executable is this taito-go binary, root the checkout with legacy/.
	executable, root string

	hostOptions
	// args are the command and its arguments, invocation and command the
	// address of the command.
	args       []string
	invocation address.Invocation
	command    string

	container
}

// container is how the host runs the tools container.
type container struct {
	containerHome, containerRoot, entrypoint string
	// extensionPaths are the extension directories in the container,
	// separated by semicolons; extensionDirs the same on the host.
	extensionPaths  string
	extensionDirs   []string
	extensionMounts []string
	networks, links []string
	publish         string
	privileged      bool
	adminKey        string
}

// RunHost implements the host launcher for compatibility commands. root is
// the checkout that contains legacy/.
func RunHost(
	ctx context.Context,
	runner process.Runner,
	streams process.IO,
	root string,
	args []string,
) error {
	executable, err := goExecutable()

	if err != nil {
		return err
	}

	launch := &host{
		ctx:        ctx,
		runner:     process.Use(runner),
		streams:    streams,
		executable: executable,
		root:       root,
	}

	return launch.main(args)
}

func (launch *host) printf(format string, args ...any) {
	_, _ = fmt.Fprintf(launch.streams.Stdout, format, args...)
}

// fail prints a message to standard error and returns status 1.
func (launch *host) fail(format string, args ...any) error {
	writeLine(launch.streams.Stderr, fmt.Sprintf(format, args...))
	return ExitStatus(1)
}

func (launch *host) main(args []string) error {
	// Messages, and the host scripts that run Taito again, use the
	// command that the user typed, here and in the container.
	setenv(commandVariable, cliname.Command)

	if os.Geteuid() == 0 {
		return launch.fail("This script should not be run as root")
	}

	launch.parseOptions(args)

	if !launch.shellCommand {
		if err := misplacedPlan(launch.args); err != nil {
			writeLine(launch.streams.Stderr, fmt.Sprintf("%s: %v", commandName(), err))
			return ExitStatus(2)
		}
	}

	hostOS := launch.exportHost()

	home := taitoHome()
	legacy := filepath.Join(launch.root, "legacy")
	versioned := fileExists(filepath.Join(launch.root, "VERSION"))

	launch.exportPaths(home, legacy)

	if launch.upgrade && versioned {
		return launch.fail("Run the extracted bundle's activate-preview script to switch versions.")
	}

	if versioned {
		setenv(
			"PATH",
			filepath.Join(launch.root, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"),
		)
	}

	if _, err := enterProject(); err != nil {
		return err
	}

	params := launch.resolveInvocation()

	if message := retiredCommand(launch.commandName()); message != "" {
		return launch.fail("%s", message)
	}

	if err := launch.readConfiguration(); err != nil {
		return err
	}

	launch.containerHome = containerHomeOf(launch.rootUser)
	launch.readExtensions()

	if launch.mode == "autocomplete" || launch.mode == "descriptions" {
		return launch.complete()
	}

	if launch.upgrade {
		return launch.hostBash(`taito::core::upgrade "$1"`, dockerPlatformOption(launch.platform))
	}

	if launch.admin {
		if err := launch.readAdminKey(); err != nil {
			return err
		}
	}

	queues, err := newHostQueues(home, launch.containerHome)

	if err != nil {
		return err
	}

	defer queues.close()

	if hostOS == "windows" && fileExists("docker.exe") {
		launch.printf(
			"\nCurrent directory contains docker.exe. Execute the command in some\nother directory.\n",
		)

		return ExitStatus(1)
	}

	if err := queues.start(launch); err != nil {
		return err
	}

	launch.linkDatabases(params)

	if launch.command == "trouble" {
		_ = launch.runner.Run(
			launch.ctx,
			process.New("", "less", filepath.Join(legacy, "trouble.txt")),
			launch.streams,
		)

		return nil
	}

	return launch.runContainer(home, hostOS, versioned, queues, params)
}

// exportPaths exports the paths of the taito installation.
func (launch *host) exportPaths(home, legacy string) {
	for _, variable := range [][2]string{
		{"taito_home_path", home}, {"taito_cli_path", legacy}, {"taito_checkout_path", launch.root},
		{"taito_plugins_path", filepath.Join(legacy, "plugins")}, {"taito_src_path", filepath.Join(legacy, "src")},
		{"taito_lib_path", filepath.Join(legacy, "lib")}, {"taito_util_path", filepath.Join(legacy, "src", "util")},
	} {
		setenv(variable[0], variable[1])
	}
}

// resolveInvocation resolves the command address, keeping the argument
// boundaries, and returns the parameters for the container.
func (launch *host) resolveInvocation() []string {
	if launch.shellCommand {
		launch.invocation = address.Invocation{Environment: "local"}

		if len(launch.args) > 0 {
			launch.command = strings.ToLower(launch.args[0])
		}
	} else {
		launch.invocation = address.Resolve(launch.args)
		launch.args = launch.invocation.Words
		launch.command = launch.invocation.Address
	}

	params := slices.Concat(launch.options, launch.args)

	if strings.Join(params, " ") == "" {
		params = []string{"--help"}
	}

	return params
}

// runContainer runs the command in the tools container, and then the
// requests that it queued for after it exited.
func (launch *host) runContainer(
	home, hostOS string,
	versioned bool,
	queues *hostQueues,
	params []string,
) error {
	scopedHelp := launch.invocation.Help

	if launch.shellCommand {
		scopedHelp = slices.Contains(params, "-h")
	}

	pipeToLess := scopedHelp || slices.Contains(launch.options, "-h") ||
		slices.Contains(launch.options, "--help") ||
		launch.command == "trouble" ||
		launch.command == "readme"

	launch.selectEntrypoint(hostOS, versioned)

	if err := launch.checkImageRuntime(); err != nil {
		return err
	}

	if err := launch.publishPorts(pipeToLess); err != nil {
		return err
	}

	launch.privileged = strings.HasPrefix(launch.command, "storage")

	run := launch.dockerRun(home, process.IsTerminal(launch.streams.Stdout) && !pipeToLess)
	run.settings = launch.dockerSettings(queues)
	command := process.New("", run.arguments(params)...)
	command.Secrets = []string{"taito_admin_key=" + launch.adminKey}

	if pipeToLess {
		command = launch.pager(command)
	}

	if err := statusOf(launch.runner.Run(launch.ctx, command, launch.streams)); err != nil {
		return err
	}

	// Run the requests queued for after the container has exited.
	return statusOf(launch.runner.Run(launch.ctx,
		launch.bashCommand(`set -e; eval "$(cat "$1")"`, queues.foreground), launch.streams))
}

// commandName is the name of the command without its environment and
// target.
func (launch *host) commandName() string {
	name, _, _ := strings.Cut(launch.command, ":")
	return name
}

// readConfiguration reads the user and project configuration, and the
// settings of a project given with --project.
func (launch *host) readConfiguration() error {
	setenv("taito_image", defaultImage)

	if launch.shellCommand {
		setenv("taito_target_env", "local")
		setenv("taito_env", "")

		_ = os.Unsetenv("taito_command")
	} else {
		setenv("taito_target_env", launch.invocation.Environment)
		setenv("taito_target", launch.invocation.Target)
		setenv("taito_dest_env", launch.invocation.Destination)
		setenv("taito_command", launch.invocation.Name)
		setenv("taito_env", launch.invocation.Environment)
	}

	if err := launch.loadConfiguration("user"); err != nil {
		return err
	}

	if launch.shellCommand {
		setenv("taito_env", "local")
	}

	if launch.project != "" {
		if err := launch.checkoutProject(); err != nil {
			return err
		}
	}

	extra := []string{launch.executable}
	// A remote database proxy publishes the port of the selected database.
	if launch.commandName() == "db-proxy" && !launch.invocation.Help && !launch.wantsHelp() {
		extra = append(extra, launch.invocation.Target)
	}

	return launch.loadConfiguration("project", extra...)
}

// wantsHelp reports whether the options or the arguments of the command
// ask for help.
func (launch *host) wantsHelp() bool {
	return slices.Contains(launch.commandArgs(), "--help") ||
		slices.Contains(launch.options, "-h") ||
		slices.Contains(launch.options, "--help")
}

func (launch *host) commandArgs() []string {
	if len(launch.args) < 2 {
		return nil
	}

	return launch.args[1:]
}

// loadConfiguration runs a stage of legacy/src/host-config.bash and
// replaces this process's environment with the result.
func (launch *host) loadConfiguration(stage string, extra ...string) error {
	loader := filepath.Join(os.Getenv("taito_src_path"), "host-config.bash")
	return loadEnvironment(launch.ctx, launch.runner, launch.streams, loader, stage, extra...)
}

// checkoutProject clones or updates the configuration of a project given
// with --project, and changes to it.
func (launch *host) checkoutProject() error {
	directory := filepath.Join(os.Getenv("taito_home_path"), ".taito", "projects", launch.project)
	organization := os.Getenv("vc_organization")
	quiet := process.IO{Stdin: launch.streams.Stdin, Stdout: io.Discard, Stderr: io.Discard}
	git := func(streams process.IO, args ...string) error {
		return statusOf(
			launch.runner.Run(launch.ctx, process.New(directory, "git").With(args...), streams),
		)
	}

	if !fileExists(directory) {
		if organization == "" {
			return launch.fail("ERROR: vc_organization is not set.")
		}

		if err := os.MkdirAll(directory, 0o755); err != nil {
			return err
		}

		if !launch.quiet {
			launch.printf("Cloning %s/%s.git into %s\n", organization, launch.project, directory)
		}

		if err := git(
			quiet, "clone", "--no-checkout", "--depth", "1", "-b", "dev", "--single-branch",
			"--filter=blob:none", organization+"/"+launch.project+".git", ".",
		); err != nil {
			return err
		}

		if err := git(quiet, "checkout", "dev", "--", "*", "*.json"); err != nil {
			return err
		}
	} else {
		if !launch.quiet {
			launch.printf("Using configurations in %s\n", directory)
		}

		streams := launch.streams
		streams.Stdout = io.Discard

		if err := git(streams, "pull"); err != nil {
			return err
		}
	}

	if err := os.Chdir(directory); err != nil {
		return err
	}

	_, err := enterProject()

	return err
}

// readExtensions reads the enabled extensions and their container paths.
func (launch *host) readExtensions() {
	home := os.Getenv("taito_home_path")
	projectPath := os.Getenv("taito_project_path")

	var paths []string

	for _, spec := range strings.Fields(os.Getenv("taito_extensions") + " " + os.Getenv("taito_global_extensions")) {
		local := extension.Directory(spec, home, projectPath)
		launch.extensionDirs = append(launch.extensionDirs, local)

		// Git and archive extensions are in ~/.taito/extensions, which the
		// container mounts with ~/.taito. A directory that is not there
		// yet only adds a root without plugins.
		if relative, ok := extension.Downloaded(spec); ok {
			paths = append(
				paths,
				launch.containerHome+"/.taito/extensions/"+filepath.ToSlash(relative),
			)

			continue
		}

		mounted := rebase(local, home, launch.containerHome)
		paths = append(paths, mounted)
		launch.extensionMounts = append(launch.extensionMounts, local+":"+mounted)
	}

	launch.extensionPaths = strings.Join(paths, ";")
}

// complete prints the command suggestions of the built-in plugins and the
// enabled extensions.
func (launch *host) complete() error {
	exports := filepath.Join(os.Getenv("taito_lib_path"), "bash", "host_exports.bash")
	filter := strings.Join(launch.args, " ")
	script := filepath.Join(os.Getenv("taito_plugins_path"), launch.mode)

	if err := launch.hostBash(`. "$1"; "$2" "$3"`, exports, script, filter); err != nil {
		return err
	}

	quiet := launch.streams
	quiet.Stderr = io.Discard

	for _, directory := range launch.extensionDirs {
		command := launch.bashCommand(
			`. "$1"; "$2" "$3"`,
			exports,
			filepath.Join(directory, launch.mode),
			filter,
		)
		_ = launch.runner.Run(launch.ctx, command, quiet)
	}

	return nil
}

// readAdminKey reads the administrator key without echoing it.
func (launch *host) readAdminKey() error {
	launch.printf("Admin encryption/decryption key:\n")

	if launch.streams.Stdin == nil {
		launch.streams.Stdin = os.Stdin
	}

	var key string
	var err error

	if file, ok := launch.streams.Stdin.(*os.File); ok && term.IsTerminal(int(file.Fd())) {
		key, err = prompt.ReadHidden(launch.ctx, int(file.Fd()))
	} else {
		// Read only the key line, leaving the rest of the input to Docker.
		key, err = prompt.ReadLineContext(launch.ctx, launch.streams.Stdin)
		key = strings.TrimSuffix(key, "\n")
	}

	if launch.ctx.Err() != nil {
		return context.Cause(launch.ctx)
	}

	if err != nil && key == "" && !errors.Is(err, io.EOF) {
		return err
	}

	if err := admin.ValidateKey(key); err != nil {
		launch.printf("ERROR: %s\n", err)
		return ExitStatus(1)
	}

	launch.adminKey = key

	return nil
}

// pager shows command help through less without the terminal control
// characters.
func (launch *host) pager(command process.Command) process.Command {
	filter := `grep -axv "'.*'"`

	if os.Getenv("taito_host_os") == "macos" {
		filter = `tr -d "'[:cntrl:]'"`
	}

	script := `"$@" | tr '\r\n' '\275\276' | ` + filter + ` | tr '\275\276' '\r\n' | tail -n +3 | less -XFRS`
	paged := process.Bash(script, command.Arguments...)
	paged.Environment, paged.Secrets = command.Environment, command.Secrets

	return paged
}

// bashCommand runs a script with the host Bash helper functions. The
// paths of the helpers are positional parameters, so that a checkout path
// with quotes or dollars cannot break the script.
func (launch *host) bashCommand(script string, args ...string) process.Command {
	host := filepath.Join(os.Getenv("taito_lib_path"), "bash", "host.bash")
	core := filepath.Join(os.Getenv("taito_src_path"), "core.bash")

	return process.Bash(
		`. "$1"; . "$2"; shift 2; `+script,
		append([]string{host, core}, args...)...)
}

func (launch *host) hostBash(script string, args ...string) error {
	return statusOf(
		launch.runner.Run(launch.ctx, launch.bashCommand(script, args...), launch.streams),
	)
}
