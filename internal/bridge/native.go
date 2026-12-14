package bridge

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/style"
	"github.com/TaitoUnited/taito-go/internal/workflow"
)

// nativeStep is a chain step that runs in Go. It sees the environment of the
// chain, like a Bash handler, and can call the Bash helper functions that
// other plugins still share.
type nativeStep struct {
	ctx     context.Context
	runner  process.Runner
	streams process.IO
	getenv  func(string) string
	// lookup is getenv that tells unset variables from empty ones, for
	// values where that matters, such as fetched secrets. Steps without it
	// take empty variables as unset.
	lookup func(string) (string, bool)
	// environment holds the chain variables of this step, for the commands
	// it runs.
	environment []string
	args        []string
	// next runs the remaining steps with args, for steps that clean up
	// after them or change their arguments.
	next func(args []string) error
	// state holds the values that steps pass on, see chainState.
	state *chainState
}

// nativeHandler runs a step. It returns errStopChain to end the chain
// successfully; any other error ends it with that error. A nil error
// continues with the remaining steps and the same arguments.
type nativeHandler func(step nativeStep) error

var errStopChain = workflow.ErrStop

// lookupenv returns a variable of the step and whether it is set.
func (step nativeStep) lookupenv(name string) (string, bool) {
	if step.lookup == nil {
		value := step.getenv(name)
		return value, value != ""
	}

	return step.lookup(name)
}

func (step nativeStep) printf(format string, args ...any) {
	_, _ = fmt.Fprintf(step.streams.Stdout, format, args...)
}

func (step nativeStep) println(lines ...string) {
	for _, line := range lines {
		writeLine(step.streams.Stdout, line)
	}
}

// first returns the first argument, or "" without arguments.
func (step nativeStep) first() string {
	if len(step.args) > 0 {
		return step.args[0]
	}

	return ""
}

// require reports a missing variable like Bash's ${name:?}.
func (step nativeStep) require(names ...string) error {
	for _, name := range names {
		if step.getenv(name) == "" {
			_, _ = fmt.Fprintf(step.stderr(), "%s: parameter null or not set\n", name)
			return ExitStatus(1)
		}
	}

	return nil
}

// eprintln prints lines to stderr.
func (step nativeStep) eprintln(lines ...string) {
	for _, line := range lines {
		writeLine(step.stderr(), line)
	}
}

// fail prints message as an error, and the lines after it, to stderr and
// fails with status 1.
func (step nativeStep) fail(message string, lines ...string) error {
	step.eprintln(append([]string{"ERROR: " + message}, lines...)...)
	return ExitStatus(1)
}

func (step nativeStep) stderr() io.Writer {
	if step.streams.Stderr == nil {
		return os.Stderr
	}

	return step.streams.Stderr
}

// tolerated drops the failure err of a command whose failure the step
// tolerates, except an interrupt, which stops the step.
func (step nativeStep) tolerated(err error) error {
	if process.IsInterrupted(step.ctx, err) {
		return err
	}

	return nil
}

// cleanup returns step for cleanup that must run after an interrupt too,
// such as stopping what the step started: its commands still start once
// taito has been interrupted.
func (step nativeStep) cleanup() nativeStep {
	step.ctx = context.WithoutCancel(step.ctx)
	return step
}

// run runs command with the chain variables of this step.
func (step nativeStep) run(command process.Command) error {
	command.Inherited = append(step.variables(), command.Inherited...)
	return statusOf(step.runner.Run(step.ctx, command, step.streams))
}

// runTo runs command with its output in out.
func (step nativeStep) runTo(command process.Command, out io.Writer) error {
	command.Inherited = append(step.variables(), command.Inherited...)

	return statusOf(
		step.runner.Run(
			step.ctx,
			command,
			process.IO{Stdin: step.streams.Stdin, Stdout: out, Stderr: step.streams.Stderr},
		),
	)
}

// output runs command with the chain variables of this step and returns
// its stdout. Its stderr goes to stderr.
func (step nativeStep) output(command process.Command, stderr io.Writer) (string, error) {
	command.Inherited = append(step.variables(), command.Inherited...)
	output, err := step.runner.Output(step.ctx, command, stderr)

	return string(output), statusOf(err)
}

// bash runs script with the shared Bash helper functions.
func (step nativeStep) bash(script string, args ...string) error {
	return step.run(process.Bash(script, args...))
}

// title prints the plugin title like taito::print_plugin_title.
func (step nativeStep) title() {
	name := filepath.Base(step.getenv("taito_plugin_path"))
	step.printf(
		"\n%s\n",
		style.EchoEscapes(
			step.getenv("taito_command_context_prefix")+step.getenv("H1s")+name+step.getenv("H1e"),
		),
	)
}

// printTitle prints a section title.
func (step nativeStep) printTitle(title string) {
	step.printf("\n%s\n", style.EchoEscapes(step.getenv("H2s")+title+step.getenv("H2e")))
}

// note prints lines between the note styles.
func (step nativeStep) note(lines ...string) {
	step.println(step.noted(lines...)...)
}

// noted returns lines between the note styles.
func (step nativeStep) noted(lines ...string) []string {
	return slices.Concat(
		[]string{style.EchoEscapes(step.getenv("NOTEs"))},
		lines,
		[]string{style.EchoEscapes(step.getenv("NOTEe"))},
	)
}

// taito runs a nested Taito command with the configured runtime options.
func (step nativeStep) taito(environment []string, args ...string) error {
	command := step.taitoCommand(nil, args...)
	command.Environment = environment

	return step.run(command)
}

// taitoCommand is a nested Taito command: taito FLAGS OPTIONS ARGS, where
// OPTIONS are the configured runtime options.
func (step nativeStep) taitoCommand(flags []string, args ...string) process.Command {
	return process.New("", "taito").
		With(flags...).
		With(strings.Fields(step.getenv("taito_options"))...).
		With(args...)
}

// continueWith runs the remaining steps with args and then cleanup, like a
// Bash EXIT trap around taito::call_next, and ends the chain of this step.
func (step nativeStep) continueWith(args []string, cleanup func()) error {
	if cleanup == nil {
		cleanup = func() {}
	}

	if step.next == nil {
		cleanup()
		return nil
	}

	err := step.next(args)

	cleanup()

	if err != nil {
		return err
	}

	return errStopChain
}

// httpClient makes the HTTP requests of the steps. The timeout keeps a
// slow service from stalling a command.
var httpClient = &http.Client{Timeout: 10 * time.Second}

// hasArg reports whether arg is one of the arguments.
func (step nativeStep) hasArg(arg string) bool {
	return slices.Contains(step.args, arg)
}

// usageError reports the unexpected arguments of a step with its usage and
// fails with status 2, like a command line usage error.
func (step nativeStep) usageError(usage string, unexpected []string) error {
	step.eprintln(
		"ERROR: Unexpected arguments: "+process.QuoteArgs(unexpected),
		"Usage: taito "+usage,
	)

	return ExitStatus(2)
}

// ci reports whether the command runs in CI/CD mode.
func (step nativeStep) ci() bool {
	return step.getenv("taito_mode") == "ci"
}

// verbose reports whether the command runs in verbose mode.
func (step nativeStep) verbose() bool {
	return step.getenv("taito_verbose") == "true"
}

// untestedImage is the image to deploy. CI/CD deploys the images that it
// built with the -untested suffix, unless taitoflag_images_exist tells
// that the images already existed.
func (step nativeStep) untestedImage(image string) string {
	if step.ciBuilds() && !strings.HasSuffix(image, "-untested") && !imagesExist() {
		return image + "-untested"
	}

	return image
}

// imagesExistFlag tells the later steps that the images of the tag were
// already in the registry, so nothing was built.
const imagesExistFlag = "./taitoflag_images_exist"

// imagesExist reports whether the images of the tag were already in the
// registry, so nothing was built.
func imagesExist() bool {
	return isFile(imagesExistFlag)
}

// ciBuilds reports whether CI/CD builds the images, with ci_exec_build=true.
func (step nativeStep) ciBuilds() bool {
	return step.ci() && step.getenv("ci_exec_build") == "true"
}

// ciSkipsBuild reports whether CI/CD uses existing images, with
// ci_exec_build=false.
func (step nativeStep) ciSkipsBuild() bool {
	return step.ci() && step.getenv("ci_exec_build") == "false"
}

// withSSHAgent runs command under a new ssh-agent when no agent is running
// and ssh-agent is installed. Otherwise it returns false.
func withSSHAgent(getenv func(string) string, command process.Command) (process.Command, bool) {
	if getenv("SSH_AUTH_SOCK") != "" {
		return command, false
	}

	agent, err := exec.LookPath("ssh-agent")

	if err != nil {
		return command, false
	}

	command.Arguments = append([]string{agent}, command.Arguments...)

	return command, true
}

// sleepFor waits like sleepContext. Tests replace it.
var sleepFor = sleepContext

// sleepContext waits for d or until ctx is done.
func sleepContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)

	defer timer.Stop()

	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// sleep waits for d, or until the command is cancelled.
func (step nativeStep) sleep(d time.Duration) error {
	return sleepFor(step.ctx, d)
}
