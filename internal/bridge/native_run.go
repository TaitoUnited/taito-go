package bridge

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/TaitoUnited/taito-go/internal/process"
)

// The run plugin runs the commands of the run_for_PLUGIN, run_bg_for_PLUGIN
// and run_after_for_PLUGIN settings when PLUGIN implements the command, and
// the scripts/run scripts of the command.

// runCommands returns the commands of the settings named prefix+PLUGIN,
// sorted by name, whose plugin is in the handler chain.
func (step nativeStep) runCommands(prefix string) []string {
	entries := step.environ()
	slices.Sort(entries)

	var commands []string

	for _, entry := range entries {
		name, value, _ := strings.Cut(entry, "=")

		if plugin, ok := strings.CutPrefix(name, prefix); ok && step.chainHasPluginSuffix(plugin) {
			commands = append(commands, value)
		}
	}

	return commands
}

// runScript is the scripts/run script of the command, with suffix.
func (step nativeStep) runScript(suffix string) string {
	return step.getenv("run_scripts_location") + "/taito-" + step.getenv("taito_command") + suffix
}

func runApplies(prefixes []string, suffix string) func(nativeStep) bool {
	return func(step nativeStep) bool {
		// Without run_scripts_location the step fails, as the Bash hook did.
		if step.getenv("run_scripts_location") == "" || fileExists(step.runScript(suffix)) {
			return true
		}

		return slices.ContainsFunc(
			prefixes,
			func(prefix string) bool { return len(step.runCommands(prefix)) > 0 },
		)
	}
}

// shellCommand announces a configured shell command, in verbose mode, and
// returns it.
func (step nativeStep) shellCommand(command string) process.Command {
	step.title()
	out, done := step.verboseOutput()
	_, _ = fmt.Fprintln(out, "Running command: "+command)

	done()

	return process.New("", "sh", "-c", command)
}

// runCommandScript runs the scripts/run script of the command, if any.
func (step nativeStep) runCommandScript(suffix string) error {
	if err := step.require("run_scripts_location", "taito_command"); err != nil {
		return err
	}

	script := step.runScript(suffix)

	if !fileExists(script) {
		return nil
	}

	step.set("taito_hook_command_executed", "true")
	step.title()
	step.println("Running script "+script+":", "")

	return step.bash(
		`taito::execute_with_ssh_agent "$@"`,
		append([]string{script}, step.args...)...)
}

// runBeforeCommand starts the run_bg_for_ commands, runs the run_for_
// commands and the scripts/run/taito-COMMAND script. The background
// commands are stopped once the rest of the chain has run.
func (step nativeStep) runBeforeCommand() error {
	ctx, cancel := context.WithCancel(step.ctx)

	var background sync.WaitGroup

	stop := func() {
		cancel()
		background.Wait()
	}
	commands := step.runCommands("run_bg_for_")

	for _, command := range commands {
		run := step.shellCommand(command)
		run.Inherited = step.variables()
		// Like a background job of a script, it does not read the terminal.
		background.Go(func() {
			_ = step.runner.Run(
				ctx,
				run,
				process.IO{Stdout: step.streams.Stdout, Stderr: step.stderr()},
			)
		})
	}

	err := step.runShellCommands("run_for_")

	if err == nil {
		err = step.runCommandScript("")
	}

	if err != nil || len(commands) == 0 {
		stop()
		return err
	}

	return step.continueWith(step.args, stop)
}

// runShellCommands runs the commands of the settings named prefix+PLUGIN.
func (step nativeStep) runShellCommands(prefix string) error {
	for _, command := range step.runCommands(prefix) {
		if err := step.run(step.shellCommand(command)); err != nil {
			return err
		}
	}

	return nil
}

// runAfterCommand runs the scripts/run/taito-COMMAND#post.sh script and the
// run_after_for_ commands.
func (step nativeStep) runAfterCommand() error {
	if err := step.runCommandScript("#post.sh"); err != nil {
		return err
	}

	return step.runShellCommands("run_after_for_")
}
