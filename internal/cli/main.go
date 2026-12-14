package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"unicode"

	"github.com/spf13/cobra"

	"github.com/TaitoUnited/taito-go/internal/bridge"
	"github.com/TaitoUnited/taito-go/internal/bridge/address"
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
		code, message := exitStatus(err)

		if message != "" {
			writeNote(os.Stderr, ui.Bad, "%s", message)
		}

		os.Exit(code)
	}
}

// preferOwnLauncher puts the directory of this binary first on PATH when
// it is the bin directory of a release bundle or a checkout: the binary is
// named rootName there, and the compatibility runtime is in ../legacy. The
// commands that taito-go starts, such as the scripts, tasks and plugin
// steps of a project, then reach this version when they call taito-go,
// and not another one that comes later on PATH. Neither directory holds a
// taito, so a call of taito still reaches Taito CLI 1.x, if installed.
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

	if filepath.Base(path) != rootName ||
		!executableFile(bridge.LegacyRuntime(filepath.Dir(directory))) {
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

// executableFile tells whether path is a file that its owner may run.
func executableFile(path string) bool {
	info, err := os.Stat(path)

	return err == nil && info.Mode().IsRegular() && info.Mode()&0o100 != 0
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

	return 1, message
}

func run(ctx context.Context, app *App, args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case bridge.ResolveCommand:
			return address.WriteResolved(app.Stdout, args[1:])
		case bridge.ContractVersionCommand:
			_, err := fmt.Fprintln(app.Stdout, bridge.ContractVersion)
			return err
		case bridge.ProjectDirectoryCommand:
			return bridge.WriteProjectDirectory(app.Stdout)
		case bridge.ProjectEnvironmentCommand:
			return bridge.WriteProjectEnvironment(app.Stdout, args[1:])
		case bridge.HostActionCommand:
			return bridge.RunHostAction(ctx, app.Runner, app.streams(), args[1:])
		case bridge.ProviderCommand:
			return bridge.RunProvider(app.streams(), args[1:])
		case bridge.RuntimeCommand:
			// Extension steps call the helper commands as 'taito ext' in the
			// tools container too, where taito is the compatibility launcher.
			if helper := withoutQuiet(args[1:]); len(helper) > 0 && helper[0] == "ext" {
				return run(ctx, app, helper)
			}

			return bridge.RunRuntime(ctx, app.Runner, app.streams(), args[1:])
		case bridge.ChainNextCommand:
			return bridge.RunChain(ctx, app.Runner, app.streams(), os.LookupEnv, args[1:])
		}
	}

	root := newRoot(app)

	// Completion reads the configuration only: it fetches no plugins.
	if _, _, discover := discovery(args); discover {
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
	// legacyOpen sees the global options too: with them, open is native.
	case isNative(root, native) && !app.legacyOpen(native) && !app.legacyZone(root, native) &&
		!app.legacySecretExport(native):
		root.SetArgs(native)
		return root.ExecuteContext(ctx)
	}

	// Built-in commands win over those of plugins, which win over short
	// commands.
	if app.pluginCommand(root, native) {
		root.SetArgs(native)
		return root.ExecuteContext(ctx)
	}

	// A project that the compatibility runtime still runs gets the short
	// forms that expand, and the runtime for the rest. Elsewhere a short
	// form that does not expand, and a command that nobody knows, fail.
	runtime := app.usesRuntime()
	mode, prefix, discover := discovery(args)

	if short, translated, err := app.shortCommand(
		root,
		native,
	); !discover && translated && (err == nil || !runtime) {
		if err != nil {
			return err
		}

		root.SetArgs(short)

		return root.ExecuteContext(ctx)
	}

	if discover {
		if err := app.writeShortSuggestions(root, mode, prefix); err != nil {
			return err
		}

		if handled, err := app.writeProjectSuggestions(root, mode, prefix); handled || err != nil {
			return err
		}

		if err := writeNativeSuggestions(app.Stdout, root, mode, prefix); err != nil {
			return err
		}
	}

	if !runtime {
		if discover {
			return nil
		}

		// The bare name of a group shows its actions.
		if cmd, rest, err := root.Find(
			withoutGlobals(root, native),
		); err == nil && cmd != root && cmd.HasSubCommands() && len(rest) == 0 {
			root.SetArgs(append(slices.Clone(native), "--help"))

			return root.ExecuteContext(ctx)
		}

		return app.unknownCommand(root, native)
	}

	if len(args) == 1 && args[0] == "--legacy-help" {
		args = []string{"--help"}
	}

	if runner := containerRunner(); runner != "" {
		if discover {
			args = append([]string{"-q"}, args...)
		}

		return bridge.LaunchContainer(runner, args)
	}

	checkout, err := bridge.FindLegacyRoot()

	if err != nil {
		if discover {
			return nil
		}

		return err
	}

	return bridge.RunHost(ctx, app.Runner, app.streams(), checkout, args)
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
