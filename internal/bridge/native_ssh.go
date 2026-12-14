package bridge

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/process"
)

// sshOptions uses ~/.ssh/config.taito as the configuration when it exists.
func sshOptions() []string {
	config, err := homePath(".ssh", "config.taito")

	if err != nil || !fileExists(config) {
		return nil
	}

	return []string{"-F" + config}
}

// sshForward expands the variables of a forward setting, like envsubst,
// into ssh arguments.
func (step nativeStep) sshForward(value string) []string {
	return strings.Fields(os.Expand(value, step.getenv))
}

func (step nativeStep) ssh(args ...string) error {
	return step.tool("ssh", append(sshOptions(), args...)...)
}

func (step nativeStep) sshAuthNote() error {
	step.pause("", "NOTE: The current ssh plugin implementation uses keys that have been stored",
		"in your ~/.ssh directory. The plugin doesn't currently support admin mode.",
		"Thus, your local ssh keys will also be used when executing as admin.", "",
		"The implementation uses ~/.ssh/config.taito as ssh config file if the file", "exists.", "",
		"Press enter to continue.")

	return nil
}

// sshDatabaseProxy opens the ssh_db_proxy tunnel until enter is pressed.
// A control socket lets Taito close the tunnel afterwards.
func (step nativeStep) sshDatabaseProxy() error {
	forward := step.sshForward(step.getenv("ssh_db_proxy"))

	if len(forward) == 0 {
		return nil
	}

	directory, err := os.MkdirTemp("", "taito-ssh-")

	if err != nil {
		return err
	}

	defer os.RemoveAll(directory)

	socket := filepath.Join(directory, "control")
	args := append(
		[]string{"-4", "-f", "-N", "-M", "-S", socket, "-o", "ExitOnForwardFailure=yes"},
		forward...)

	if err := step.ssh(args...); err != nil {
		return err
	}

	step.println("", "Database connection details:")
	step.pause(
		append(
			step.dbProxyDetails(step.getenv("database_port")),
			"",
			"",
			"Press enter to shutdown proxy",
		)...)

	// The tunnel runs in the background, so it is closed after Ctrl-C too.
	err = step.cleanup().ssh("-S", socket, "-O", "exit", forward[len(forward)-1])

	if step.ctx.Err() != nil {
		return context.Cause(step.ctx)
	}

	return err
}

// sshForwardProxies opens the ssh_forward_for_PLUGIN tunnels of the
// plugins in the chain for commands that need a database proxy. The
// tunnels close by themselves after a while.
func (step nativeStep) sshForwardProxies() error {
	var plugins []string

	for _, variable := range step.environ() {
		name, _, _ := strings.Cut(variable, "=")

		if plugin, ok := strings.CutPrefix(name, "ssh_forward_for_"); ok {
			plugins = append(plugins, plugin)
		}
	}

	slices.Sort(plugins)

	for _, plugin := range plugins {
		if step.getenv("ssh_proxy_running") == "true" || !step.chainHasPluginSuffix(plugin) {
			continue
		}

		step.title()
		step.println("Starting db proxy")
		forward := step.sshForward(step.getenv("ssh_forward_for_" + plugin))
		args := append(
			append([]string{"-4", "-f", "-o", "ExitOnForwardFailure=yes"}, forward...),
			"sleep",
			"5000",
		)

		if step.ssh(args...) != nil {
			step.println(
				"WARN: SSH connection failed with options " + strings.Join(
					append(sshOptions(), forward...),
					" ",
				) + ".",
			)
		}

		step.set("ssh_proxy_running", "true")
	}

	return nil
}

func (step nativeStep) sshShell() error {
	if step.getenv("taito_target") != "" {
		return nil
	}

	if err := step.require("taito_host", "taito_host_dir"); err != nil {
		return err
	}

	return step.ssh(
		"-t",
		step.getenv("taito_host"),
		"cd "+process.Quote(step.getenv("taito_host_dir"))+"; bash",
	)
}

func (step nativeStep) sshRun() error {
	return step.run(process.New("", "ssh").With(sshOptions()...).With(step.args...))
}

// RemoteHostCommand returns the ssh command that runs args in taito_host_dir
// of taito_host, after the taito-config.sh there, like the workaround of
// taito::execute_on_host for the docker commands of remote environments
// that run on a host of their own. It reports false for other commands.
func RemoteHostCommand(getenv func(string) string, args []string) (process.Command, bool, error) {
	line := process.QuoteArgs(args)

	if getenv("taito_host") == "" || getenv("taito_env") == "local" ||
		!strings.Contains(line, "docker") ||
		slices.Contains([]string{"util-test", "test", "auth"}, getenv("taito_command")) {
		return process.Command{}, false, nil
	}

	directory := getenv("taito_host_dir")

	if directory == "" {
		return process.Command{}, true, errors.New(
			"taito_host_dir is not set: give the project directory on taito_host",
		)
	}

	script := "cd " + process.Quote(
		directory,
	) + " && if [ -f taito-config.sh ]; then . ./taito-config.sh; fi && " + line
	remote := process.New("", "ssh", "-t").
		With(sshOptions()...).
		With(getenv("taito_host"), "bash -c "+process.Quote(script))

	return remote, true, nil
}
