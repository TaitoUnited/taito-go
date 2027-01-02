package process

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/TaitoUnited/taito-go/internal/fsutil"
	"github.com/TaitoUnited/taito-go/internal/ui"
)

// IO holds the streams connected to a streaming command.
type IO struct {
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
}

// Terminal connects a command to the process's own stdin and stderr and
// writes its stdout to out.
func Terminal(out io.Writer) IO {
	return IO{Stdin: os.Stdin, Stdout: out, Stderr: os.Stderr}
}

// Runner starts external commands.
type Runner interface {
	// Run streams the command's input and output through streams.
	Run(ctx context.Context, command Command, streams IO) error
	// Output returns the command's stdout. Stderr is written to stderr when
	// it is non-nil; otherwise it is captured and attached to the error.
	Output(ctx context.Context, command Command, stderr io.Writer) ([]byte, error)
}

// Use returns runner, or the default runner when runner is nil. Provider
// clients call it so that their zero value runs real commands.
func Use(runner Runner) Runner {
	if runner == nil {
		return Default()
	}

	return runner
}

// Default returns an Exec runner that traces commands to stderr when
// verbose output is enabled through taito_verbose or TAITO_VERBOSE.
func Default() Runner {
	if Verbose() {
		return Exec{Trace: os.Stderr}
	}

	return Exec{}
}

// Verbose reports whether verbose command tracing is enabled.
func Verbose() bool {
	for _, name := range []string{"TAITO_VERBOSE", "taito_verbose"} {
		switch strings.ToLower(os.Getenv(name)) {
		case "1", "true", "yes":
			return true
		}
	}

	return false
}

// RunAll runs commands in order and stops at the first failure.
func RunAll(ctx context.Context, runner Runner, commands []Command, streams IO) error {
	return RunEach(ctx, runner, commands, streams, nil)
}

// RunEach is RunAll with a hook that may complete each command just before
// it runs, for example with secrets that are only resolved when needed. A
// nil prepare leaves the commands unchanged.
func RunEach(
	ctx context.Context,
	runner Runner,
	commands []Command,
	streams IO,
	prepare func(index int, command *Command) error,
) error {
	for index, command := range commands {
		if prepare != nil {
			if err := prepare(index, &command); err != nil {
				return err
			}
		}

		// In a terminal, tell which of several steps the output that
		// follows belongs to, and that the step finished.
		named := len(commands) > 1 && ui.Terminal(streams.Stderr)
		name := fmt.Sprintf("Step %d of %d", index+1, len(commands))

		if named {
			_ = ui.Write(streams.Stderr, ui.Text(fmt.Sprintf("%s %s",
				ui.Accent.Render(ui.Pointer()), ui.Strong.Render(name+": "+Summary(command)))))
		}

		input := streams

		// A container reads its input eagerly, so only the last command
		// of a sequence gets input that is not a terminal: an earlier one
		// would use up what the last one is to read.
		if container, eager := Use(runner).(Container); eager && index < len(commands)-1 &&
			!IsTerminal(streams.Stdin) &&
			container.Active() {
			input.Stdin = nil
		}

		if err := runWithFiles(ctx, runner, command, input); err != nil {
			if len(commands) > 1 {
				return &StepError{
					Index:   index + 1,
					Total:   len(commands),
					Command: command,
					Err:     err,
				}
			}

			return err
		}

		if named {
			_ = ui.Write(streams.Stderr, ui.Status{Tone: ui.Good, Text: name + " finished"})
		}
	}

	return nil
}

// runWithFiles runs command with its Files in place: it writes them
// first and removes those that it wrote afterwards, also when the command
// fails. A file that it did not write stays.
func runWithFiles(ctx context.Context, runner Runner, command Command, streams IO) error {
	written, err := WriteFiles(command.Files)

	defer RemoveFiles(written)

	if err != nil {
		return err
	}

	return Use(runner).Run(ctx, command, streams)
}

// WriteFiles writes files, each readable by the user only, with the
// directories that they need, and returns the ones that it wrote, also
// with an error. It refuses a file outside its Root, and an Exclusive
// file that exists.
func WriteFiles(files []File) ([]File, error) {
	var written []File

	for _, file := range files {
		if err := file.check(); err != nil {
			return written, err
		}

		if file.Root != "" {
			// Through the root, so that a directory that becomes a link
			// after the check cannot lead the write outside it.
			if err := file.writeInRoot(); err != nil {
				return written, err
			}
		} else {
			if err := os.MkdirAll(filepath.Dir(file.Path), 0o700); err != nil {
				return written, fmt.Errorf("prepare the directory of %s: %w", file.Path, err)
			}

			if err := file.write(); err != nil {
				return written, err
			}
		}

		// What is at the path now is the file of this run.
		if file.written, _ = os.Lstat(file.Path); file.written == nil {
			return written, fmt.Errorf("write %s: the file is gone", file.Path)
		}

		written = append(written, file)
	}

	return written, nil
}

// write writes the file. An Exclusive file is created, never replaced:
// the creation itself fails when a file is there, so nothing can come
// between a check and the write. Another file replaces what is at its
// path in one step.
func (file File) write() error {
	if !file.Exclusive {
		err := fsutil.WriteAtomic(file.Path, 0o600, func(out io.Writer) error {
			_, err := out.Write(file.Data)
			return err
		})

		if err != nil {
			return fmt.Errorf("write %s: %w", file.Path, err)
		}

		return nil
	}

	out, err := os.OpenFile(file.Path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)

	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return file.exists()
		}

		return fmt.Errorf("write %s: %w", file.Path, err)
	}

	_, err = out.Write(file.Data)

	if closeErr := out.Close(); err == nil {
		err = closeErr
	}

	if err != nil {
		_ = os.Remove(file.Path)

		return fmt.Errorf("write %s: %w", file.Path, err)
	}

	return nil
}

// writeInRoot writes the file of a Root, with its directories, through an
// os.Root: every step resolves its path inside the root, so no symbolic
// link leads outside it, whenever the link appears. An Exclusive file is
// created, and another replaces what is at its path in one step.
func (file File) writeInRoot() (err error) {
	outside := fmt.Errorf(
		"%s is outside %s once symbolic links are followed; a link with an absolute target "+
			"counts as outside, also when it leads back in",
		file.Path,
		file.Root,
	)
	name, relErr := filepath.Rel(file.Root, file.Path)

	if relErr != nil || !filepath.IsLocal(name) {
		return outside
	}

	root, err := os.OpenRoot(file.Root)

	if err != nil {
		return fmt.Errorf("open %s: %w", file.Root, err)
	}

	defer func() { _ = root.Close() }()

	// os.Root reports a path that leaves it without a sentinel error.
	report := func(action string, err error) error {
		if strings.Contains(err.Error(), "path escapes from parent") {
			return outside
		}

		return fmt.Errorf("%s %s: %w", action, file.Path, err)
	}

	if directory := filepath.Dir(name); directory != "." {
		if err := root.MkdirAll(directory, 0o700); err != nil {
			return report("prepare the directory of", err)
		}
	}

	target := name

	if !file.Exclusive {
		target = name + ".tmp-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	}

	out, err := root.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)

	if err != nil {
		if file.Exclusive && errors.Is(err, os.ErrExist) {
			return file.exists()
		}

		return report("write", err)
	}

	_, err = out.Write(file.Data)

	if closeErr := out.Close(); err == nil {
		err = closeErr
	}

	if err == nil && target != name {
		err = root.Rename(target, name)
	}

	if err != nil {
		_ = root.Remove(target)

		return report("write", err)
	}

	return nil
}

// exists is the error of an Exclusive file that is there already.
func (file File) exists() error {
	return fmt.Errorf(
		"%s exists: Taito writes this file for the command and removes it afterwards, "+
			"so it does not replace a file that is there; remove it or choose another path",
		file.Path,
	)
}

// check refuses a file that is outside its Root once symbolic links are
// followed, and an Exclusive file that exists.
func (file File) check() error {
	if file.Exclusive {
		if _, err := os.Lstat(file.Path); err == nil {
			return file.exists()
		}
	}

	if file.Root == "" {
		return nil
	}

	root, err := filepath.EvalSymlinks(file.Root)

	if err != nil {
		return fmt.Errorf("resolve %s: %w", file.Root, err)
	}

	// The deepest directory above the file that exists.
	directory := filepath.Dir(file.Path)

	for {
		resolved, err := filepath.EvalSymlinks(directory)

		if err == nil {
			directory = resolved
			break
		}

		parent := filepath.Dir(directory)

		if parent == directory {
			return fmt.Errorf("resolve the directory of %s: %w", file.Path, err)
		}

		directory = parent
	}

	if relative, err := filepath.Rel(root, directory); err != nil || !filepath.IsLocal(relative) {
		return fmt.Errorf("%s is outside %s once symbolic links are followed", file.Path, file.Root)
	}

	return nil
}

// RemoveFiles removes files, and the directories above each that its
// Parents counts when they are empty.
func RemoveFiles(files []File) {
	for _, file := range files {
		// A file that WriteFiles wrote is removed only while it is still
		// that file: one that replaced it belongs to someone else.
		if file.written != nil && !file.Discard {
			// A file system may give a new file the inode of the one that
			// was removed, as ext4 does, so the size and the time of the
			// last change must be those of the written file as well.
			now, err := os.Lstat(file.Path)

			if err != nil || !os.SameFile(now, file.written) ||
				now.Size() != file.written.Size() ||
				!now.ModTime().Equal(file.written.ModTime()) {
				continue
			}
		}

		_ = os.Remove(file.Path)

		directory := filepath.Dir(file.Path)

		for range file.Parents {
			if os.Remove(directory) != nil {
				break
			}

			directory = filepath.Dir(directory)
		}
	}
}

// Error reports a failed command.
type Error struct {
	Command Command
	Err     error
	// Stderr holds captured diagnostics when the caller did not stream them.
	Stderr []byte
}

func (err *Error) Error() string {
	name := "command"

	if len(err.Command.Arguments) > 0 {
		name = filepath.Base(err.Command.Arguments[0])
	}

	message := fmt.Sprintf("%s: %v", name, err.Err)

	if diagnostic := strings.TrimSpace(string(err.Stderr)); diagnostic != "" {
		message += ": " + diagnostic
	}

	return message
}

func (err *Error) Unwrap() error { return err.Err }

// Stderr returns the diagnostics captured for a failed command, if any.
func Stderr(err error) string {
	var failure *Error

	if errors.As(err, &failure) {
		return string(failure.Stderr)
	}

	return ""
}

// StderrContains reports whether the diagnostics captured for a failed
// command contain any of markers, such as the error codes of a cloud CLI.
func StderrContains(err error, markers ...string) bool {
	diagnostic := Stderr(err)

	for _, marker := range markers {
		if strings.Contains(diagnostic, marker) {
			return true
		}
	}

	return false
}

// StepError reports which step of a multi-command plan failed.
type StepError struct {
	Index   int
	Total   int
	Command Command
	Err     error
}

func (err *StepError) Error() string {
	return fmt.Sprintf(
		"step %d of %d failed (%s): %v",
		err.Index,
		err.Total,
		Summary(err.Command),
		err.Err,
	)
}

func (err *StepError) Unwrap() error { return err.Err }

// Summary names a command for step reports: its Label, or else the program
// and the words that follow it up to the first option.
func Summary(command Command) string {
	if command.Label != "" {
		return command.Label
	}

	if len(command.Arguments) == 0 {
		return "command"
	}

	return label(command.Arguments[0], command.Arguments[1:])
}

// label joins the base name of program and up to two leading words of args
// that are not options.
func label(program string, args []string) string {
	words := []string{filepath.Base(program)}

	for _, argument := range args {
		if len(words) == 3 || strings.HasPrefix(argument, "-") {
			break
		}

		words = append(words, argument)
	}

	return strings.Join(words, " ")
}

// Interrupted reports that taito received a termination signal while a
// command ran. Remaining steps are skipped.
type Interrupted struct{ Signal os.Signal }

// IsInterrupted reports whether err ended a command because taito was
// interrupted or ctx was cancelled, so that callers stop instead of
// carrying on after a failure that they would otherwise tolerate.
func IsInterrupted(ctx context.Context, err error) bool {
	if err == nil {
		return false
	}

	var interrupted Interrupted

	return ctx.Err() != nil || errors.As(err, &interrupted)
}

func (err Interrupted) Error() string { return "interrupted by " + err.Signal.String() }

// ExitCode follows the shell convention of 128 plus the signal number.
func (err Interrupted) ExitCode() int {
	if signal, ok := err.Signal.(syscall.Signal); ok {
		return 128 + int(signal)
	}

	return 130
}

// Traced returns runner with every command written to trace as a
// shell-quoted line before it starts. An Exec runner traces by itself.
func Traced(runner Runner, trace io.Writer) Runner {
	if exec, ok := Use(runner).(Exec); ok {
		exec.Trace = trace
		return exec
	}

	return tracer{runner: runner, trace: trace}
}

// writeTrace writes the trace line of command to trace and, as shell
// comments after it, the files that its Files were made without because
// they do not exist.
func writeTrace(trace io.Writer, command Command) {
	blocks := []ui.Block{ui.Trace(command.String())}

	for _, file := range command.Files {
		if len(file.Skipped) > 0 {
			blocks = append(blocks, ui.Trace(
				"# skipped, not found: "+QuoteArgs(
					file.Skipped,
				)+" (rendering "+Quote(
					file.Path,
				)+")",
			))
		}
	}

	_ = ui.Write(trace, blocks...)
}

type tracer struct {
	runner Runner
	trace  io.Writer
}

func (t tracer) Run(ctx context.Context, command Command, streams IO) error {
	writeTrace(t.trace, command)
	return t.runner.Run(ctx, command, streams)
}

func (t tracer) Output(ctx context.Context, command Command, stderr io.Writer) ([]byte, error) {
	writeTrace(t.trace, command)
	return t.runner.Output(ctx, command, stderr)
}

// Exec runs commands as child processes.
type Exec struct {
	// Trace receives a shell-quoted line for every command before it starts.
	Trace io.Writer
	// Timings receives the time that every command took.
	Timings *Timings
	// GracePeriod is how long a child gets to exit after SIGTERM when the
	// context is cancelled. Zero means ten seconds.
	GracePeriod time.Duration
}

func (runner Exec) Run(ctx context.Context, command Command, streams IO) error {
	cmd := command.cmd()

	if command.Stdin == nil {
		cmd.Stdin = streams.Stdin
	}

	cmd.Stdout, cmd.Stderr = streams.Stdout, streams.Stderr

	if command.carriesSecrets() && streams.Stderr != nil {
		filter := newRedactingWriter(streams.Stderr, command)
		cmd.Stderr = filter

		defer filter.flush()
	}

	return runner.supervise(ctx, command, cmd, nil)
}

func (runner Exec) Output(ctx context.Context, command Command, stderr io.Writer) ([]byte, error) {
	cmd := command.cmd()

	var stdout, captured bytes.Buffer

	cmd.Stdout = &stdout

	if stderr != nil {
		cmd.Stderr = stderr

		if command.carriesSecrets() {
			filter := newRedactingWriter(stderr, command)
			cmd.Stderr = filter

			defer filter.flush()
		}
	} else {
		cmd.Stderr = &captured
	}

	err := runner.supervise(ctx, command, cmd, &captured)

	return stdout.Bytes(), err
}

// supervise starts cmd and waits for it; see the package documentation
// for how signals and cancellation reach the child.
func (runner Exec) supervise(
	ctx context.Context,
	command Command,
	cmd *exec.Cmd,
	captured *bytes.Buffer,
) error {
	if runner.Trace != nil {
		writeTrace(runner.Trace, command)
	}

	if runner.Timings != nil {
		defer runner.Timings.add(command, time.Now())
	}

	signals := make(chan os.Signal, 1)
	notify(signals)

	defer signal.Stop(signals)

	// Count the child as running before checking ctx, so that WithSignals
	// either cancelled ctx already or leaves a Ctrl-C to the child.
	end := foreground.start()

	defer end()

	// A command must not start once taito has been interrupted.
	if ctx.Err() != nil {
		return &Error{Command: command, Err: context.Cause(ctx)}
	}

	grace := runner.GracePeriod

	if grace == 0 {
		grace = 10 * time.Second
	}

	// A grandchild that keeps stdout or stderr open must not keep taito
	// waiting after the child has exited.
	cmd.WaitDelay = grace

	if err := cmd.Start(); err != nil {
		return &Error{Command: command, Err: err}
	}

	done := make(chan error, 1)

	go func() { done <- cmd.Wait() }()

	child := supervised{process: cmd.Process, grace: grace}
	cancelled := ctx.Done()

	for {
		select {
		case sig := <-signals:
			child.signalled(sig, true)
		case <-cancelled:
			cancelled = nil

			var interrupted Interrupted

			if errors.As(context.Cause(ctx), &interrupted) {
				// The signal that cancelled ctx reaches signals too. Adopt
				// it only if it does not arrive there.
				child.adopt, child.cause = time.After(signalSettle), interrupted.Signal
				continue
			}

			child.terminate()
		case <-child.adopt:
			child.adopt = nil

			switch {
			case child.received != nil:
			case child.cause == syscall.SIGINT && child.terminal:
				// The child got this Ctrl-C from the terminal already.
				child.received = child.cause
			default:
				child.signalled(child.cause, false)
			}
		case <-child.kill:
			_ = child.process.Kill()
		case err := <-done:
			if child.received == nil && diedOf(err, syscall.SIGINT) {
				// The child did not handle a Ctrl-C, so it interrupts taito.
				child.received = syscall.SIGINT
				foreground.interrupt(syscall.SIGINT)
			}

			return child.result(ctx, command, err, captured)
		}
	}
}

// signalSettle is how long supervise waits for a signal that cancelled the
// context to reach its own handler.
const signalSettle = 100 * time.Millisecond

// supervised tracks the shutdown of a child process.
type supervised struct {
	process *os.Process
	grace   time.Duration
	// received is the first signal, and count the number of signals.
	received os.Signal
	count    int
	// terminal is set once a Ctrl-C from the terminal was left to the child.
	terminal bool
	kill     <-chan time.Time
	// adopt fires when a signal that cancelled the context did not reach
	// the handler of the child; cause is that signal.
	adopt <-chan time.Time
	cause os.Signal
}

// signalled applies a signal that taito received. A Ctrl-C that the
// terminal delivered to the child is left to it and does not count.
// Otherwise the first signal is passed on; a second one escalates to
// SIGTERM and SIGKILL after the grace period; a third one kills the child
// at once.
func (child *supervised) signalled(sig os.Signal, caught bool) {
	if caught && childOwns(sig) {
		child.terminal = true
		return
	}

	child.count++

	switch child.count {
	case 1:
		child.received = sig
		_ = child.process.Signal(sig)
	case 2:
		child.terminate()
	default:
		_ = child.process.Kill()
	}
}

// terminate sends SIGTERM and kills the child after the grace period.
func (child *supervised) terminate() {
	_ = child.process.Signal(syscall.SIGTERM)

	if child.kill == nil {
		child.kill = time.After(child.grace)
	}
}

// diedOf reports whether err is the exit of a child that sig killed.
func diedOf(err error, sig syscall.Signal) bool {
	var exit *exec.ExitError

	if !errors.As(err, &exit) {
		return false
	}

	status, ok := exit.Sys().(syscall.WaitStatus)

	return ok && status.Signaled() && status.Signal() == sig
}

// result turns the exit of the child into the error of the command.
func (child *supervised) result(
	ctx context.Context,
	command Command,
	err error,
	captured *bytes.Buffer,
) error {
	// The child succeeded; only output that a grandchild wrote after it
	// exited was cut off.
	if errors.Is(err, exec.ErrWaitDelay) {
		err = nil
	}

	if err != nil {
		failure := &Error{Command: command, Err: err}

		if captured != nil {
			failure.Stderr = command.redact(captured.Bytes())
		}

		if child.received != nil {
			return errors.Join(Interrupted{child.received}, failure)
		}

		if ctx.Err() != nil {
			return errors.Join(context.Cause(ctx), failure)
		}

		return failure
	}

	if child.received != nil {
		return Interrupted{child.received}
	}

	if ctx.Err() != nil {
		return context.Cause(ctx)
	}

	return nil
}
