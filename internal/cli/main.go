package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/spf13/cobra"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/ui"
)

func Main() {
	app := &App{Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr}

	preferOwnLauncher(os.Executable, os.Getenv, os.Setenv)

	// The first Ctrl-C or termination signal cancels ctx, so that taito
	// starts no more commands and runs its deferred cleanup. A Ctrl-C that
	// a foreground command handles, as psql does, is left to it.
	ctx, stop := process.WithSignals(context.Background())
	err := interruption(ctx, run(ctx, app, os.Args[1:]))

	stop()

	if err != nil {
		// With --output json the error is data too, on stderr.
		os.Exit(writeFailure(os.Stderr, err, jsonErrors(app, os.Args[1:], os.Getenv),
			func(message string) { writeNote(os.Stderr, ui.Bad, "%s", message) }))
	}
}

// preferOwnLauncher puts the directory of this binary first on PATH when
// it is the bin directory of a release bundle or a checkout: the binary is
// named rootName there, in a directory bin beside the LICENSE of the
// bundle. The commands that taito-go starts, such as the scripts, tasks
// and plugin steps of a project, then reach this version when they call
// taito-go, and not another one that comes later on PATH. A binary that is
// installed among other programs, as in /usr/local/bin, changes nothing.
func preferOwnLauncher(
	executable func() (string, error),
	getenv func(string) string,
	setenv func(string, string) error,
) {
	path, err := executable()

	if err != nil {
		return
	}

	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}

	directory := filepath.Dir(path)

	if filepath.Base(path) != rootName || filepath.Base(directory) != "bin" ||
		!regularFile(filepath.Join(filepath.Dir(directory), "LICENSE")) {
		return
	}

	entries := filepath.SplitList(getenv("PATH"))

	if len(entries) > 0 && entries[0] == directory {
		return
	}

	_ = setenv(
		"PATH",
		strings.Join(slices.Concat([]string{directory}, entries), string(os.PathListSeparator)),
	)
}

// regularFile tells whether path is a file.
func regularFile(path string) bool {
	info, err := os.Stat(path)

	return err == nil && info.Mode().IsRegular()
}

// interruption adds the signal that cancelled ctx to err, so that a
// command that stopped on the cancelled context exits like one that the
// signal ended.
func interruption(ctx context.Context, err error) error {
	var interrupted process.Interrupted

	if err == nil || errors.As(err, &interrupted) || !errors.As(context.Cause(ctx), &interrupted) {
		return err
	}

	return errors.Join(interrupted, err)
}

// exitStatus maps an error to the process exit code and the message to
// print. Direct child failures can rely on streamed stderr. Wrapped
// failures retain the context added by the caller.
func exitStatus(err error) (int, string) {
	var usage UsageError

	if errors.As(err, &usage) {
		return usage.ExitCode(), fmt.Sprintf(
			"%v\nRun '%s --help' for usage.",
			usage.Err,
			usage.Command,
		)
	}

	var interrupted process.Interrupted

	if errors.As(err, &interrupted) {
		return interrupted.ExitCode(), ""
	}

	var refusal agentRefusal

	if errors.As(err, &refusal) {
		return refusal.ExitCode(), refusal.message + "\n" + refusal.hint
	}

	message := err.Error()

	var step *process.StepError

	if errors.As(err, &step) {
		message = fmt.Sprintf(
			"step %d of %d failed: %s",
			step.Index,
			step.Total,
			process.Summary(step.Command),
		)
	}

	var child *exec.ExitError

	// A step that could not start has no output of its own to explain it;
	// one that ran and failed has an exit status.
	var exited interface{ ExitCode() int }

	if step != nil && !errors.As(step.Err, &exited) {
		message += ": " + step.Err.Error()
	}

	if errors.As(err, &child) {
		if status, ok := child.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			return 128 + int(status.Signal()), ""
		}

		if step == nil {
			switch err := err.(type) { //nolint:errorlint // Only direct failures omit wrapper context.
			case *exec.ExitError:
				message = string(err.Stderr)
			case *process.Error:
				if len(err.Stderr) == 0 {
					message = ""
				}
			}
		}

		return child.ExitCode(), message
	}

	var status interface{ ExitCode() int }

	if errors.As(err, &status) {
		if step == nil {
			message = ""
		}

		return status.ExitCode(), message
	}

	if hint := toolHint(err); hint != "" {
		message += "\n" + hint
	}

	return 1, message
}

// toolHint is missingToolHint for this computer.
func toolHint(err error) string {
	return missingToolHint(err, runtime.GOOS, homebrewPrefixes)
}

func run(ctx context.Context, app *App, args []string) error {
	// Also when the command fails or is interrupted.
	defer app.removeSecretFiles()

	started := time.Now()

	defer func() { app.writeTimings(started, jsonErrors(app, args, os.Getenv)) }()

	root := newRoot(app)
	app.args = args

	// A command line that is only checked against the policy need not be
	// complete: what it would change is known without its arguments.
	if app.checkOnly {
		anyArguments(root)
	}

	// The options before the command tell which checkout the command is
	// for, with --worktree. They are read before the configuration is,
	// which routing reads for a short form: the short form of a command
	// must not run in another checkout than its long form.
	leading := withoutQuiet(args)
	globalEnvironment(root, leading[:len(leading)-len(withoutGlobals(root, leading))])

	// Completion reads the configuration only: it fetches no plugins.
	mode, prefix, discover := discovery(args)

	if discover {
		app.cachedPlugins = true
	}

	if err := quotedCommand(root, withoutQuiet(args)); err != nil {
		return err
	}

	native := app.shortOpen(root, withoutQuiet(args))

	if isNative(root, native) {
		addressed, err := app.addressedCommand(root, native)

		if err != nil {
			return err
		}

		native = addressed
	}

	switch {
	case len(native) == 1 && native[0] == "--version":
		return writeVersion(app.Stdout)
	case len(native) == 0 || len(native) == 1 && (native[0] == "-h" || native[0] == "--help" || native[0] == "help"):
		return writeRootHelp(app.Stdout, root)
	case isNative(root, native):
		root.SetArgs(native)
		return root.ExecuteContext(ctx)
	}

	// Built-in commands win over those of plugins, which win over short
	// commands.
	if app.pluginCommand(root, native) {
		root.SetArgs(native)
		return root.ExecuteContext(ctx)
	}

	// A short form expands to a command. One that does not expand, and a
	// command that nobody knows, fail.
	if !discover {
		if short, translated, err := app.shortCommand(root, native); translated {
			if err != nil {
				return err
			}

			root.SetArgs(short)

			return root.ExecuteContext(ctx)
		}
	}

	if discover {
		if err := app.writeShortSuggestions(root, mode, prefix); err != nil {
			return err
		}

		if handled, err := app.writeProjectSuggestions(root, mode, prefix); handled || err != nil {
			return err
		}

		return writeNativeSuggestions(app.Stdout, root, mode, prefix)
	}

	// The bare name of a group shows its actions.
	if cmd, rest, err := root.Find(
		withoutGlobals(root, native),
	); err == nil && cmd != root && cmd.HasSubCommands() && len(rest) == 0 {
		root.SetArgs(append(slices.Clone(native), "--help"))

		return root.ExecuteContext(ctx)
	}

	// db and env alone are the first words of short forms: they show the
	// actions of the group that the forms expand to.
	if words := withoutGlobals(root, native); len(words) > 0 && len(words) <= 2 {
		long := map[string]string{"db": "database", "env": "environment"}[words[0]]
		asked := len(words) == 1 || words[1] == "--help" || words[1] == "-h"

		if long != "" && asked {
			root.SetArgs([]string{long, "--help"})

			return root.ExecuteContext(ctx)
		}
	}

	return app.unknownCommand(root, native)
}

// quotedCommand refuses a command word that holds whitespace, such as
// 'database connect app' quoted as one word, which no command matches.
func quotedCommand(root *cobra.Command, args []string) error {
	words := withoutGlobals(root, args)

	if len(words) == 0 || strings.HasPrefix(words[0], "-") ||
		!strings.ContainsFunc(words[0], unicode.IsSpace) {
		return nil
	}

	split := slices.Concat(args[:len(args)-len(words)], strings.Fields(words[0]), words[1:])

	return UsageError{
		Command: rootName,
		Err: fmt.Errorf("the command %q is one word; pass its words separately:\n  %s",
			words[0], process.QuoteArgs(slices.Concat([]string{rootName}, split))),
	}
}

// anyArguments lets every command of the tree under cmd take any number
// of arguments.
func anyArguments(cmd *cobra.Command) {
	if cmd.Args != nil {
		cmd.Args = cobra.ArbitraryArgs
	}

	for _, sub := range cmd.Commands() {
		anyArguments(sub)
	}
}
