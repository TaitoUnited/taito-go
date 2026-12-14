package bridge

import (
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/prompt"
	"golang.org/x/term"
)

// The prompts, input and tool helpers of the Go steps.

// reply is the answer that an empty reply to a confirmation gives.
type reply string

const (
	defaultYes reply = "yes"
	defaultNo  reply = "no"
)

// confirm asks question and fails with status 130 unless the user agrees.
// taito::confirm defaults to yes.
func (step nativeStep) confirm(question string, fallback reply) error {
	if fallback == defaultYes {
		return step.bash(`taito::confirm "$@"`, question)
	}

	return step.bash(`taito::confirm "$@"`, question, string(fallback))
}

// confirmed asks question and reports whether the user agreed. Declining a
// step continues with the rest of the chain, like taito::skip_to_next. An
// interrupt reports false too, but it has cancelled the context of the
// chain, so no further command or step starts.
func (step nativeStep) confirmed(question string, fallback reply) bool {
	return step.confirm(question, fallback) == nil
}

func (step nativeStep) stdin() io.Reader {
	if step.streams.Stdin == nil {
		return os.Stdin
	}

	return step.streams.Stdin
}

// interactiveStreams are the streams of the step for tools that prompt the
// user, with stdin.
func (step nativeStep) interactiveStreams() process.IO {
	streams := step.streams
	streams.Stdin = step.stdin()

	return streams
}

// readLine reads one line from stdin without buffering past it, so later
// prompts and Bash helpers still see the rest of the input.
func (step nativeStep) readLine() string {
	line, _ := step.readAnswer()
	return line
}

// readAnswer reads one line like readLine, and reports false when the input
// ended before a line.
func (step nativeStep) readAnswer() (string, bool) {
	line, err := prompt.ReadLineContext(step.ctx, step.stdin())
	return strings.TrimRight(line, "\r\n"), err == nil || line != ""
}

// readHiddenLine reads a line without echoing it on a terminal.
func (step nativeStep) readHiddenLine() string {
	line, _ := step.readHiddenAnswer()
	return line
}

// readHiddenAnswer reads a hidden line, and reports false when the input
// ended.
func (step nativeStep) readHiddenAnswer() (string, bool) {
	if file, ok := step.stdin().(*os.File); ok && term.IsTerminal(int(file.Fd())) {
		value, err := prompt.ReadHidden(step.ctx, int(file.Fd()))

		step.println("")

		return value, err == nil
	}

	return step.readAnswer()
}

func (step nativeStep) tool(name string, args ...string) error {
	return step.run(process.New("", name).With(args...))
}

// toolTo runs a tool with its output in a file such as taito_vout.
func (step nativeStep) toolTo(variable, name string, args ...string) error {
	out, done := step.outputFile(variable)

	defer done()

	return step.runTo(process.New("", name).With(args...), out)
}

// toolOutput returns the stdout of a tool, discarding its errors.
func (step nativeStep) toolOutput(name string, args ...string) (string, error) {
	return step.output(process.New("", name).With(args...), io.Discard)
}

func homePath(elements ...string) (string, error) {
	home, err := os.UserHomeDir()

	if err != nil {
		return "", err
	}

	return filepath.Join(append([]string{home}, elements...)...), nil
}

// verboseOutput opens taito_vout, which shows details only in verbose mode.
// Close the returned closer when done.
func (step nativeStep) verboseOutput() (io.Writer, func()) {
	return step.outputFile("taito_vout")
}

// outputFile opens the output device named by variable, such as taito_dout
// for debug output.
func (step nativeStep) outputFile(variable string) (io.Writer, func()) {
	out, err := os.OpenFile(step.getenv(variable), os.O_WRONLY, 0)

	if err != nil {
		return io.Discard, func() {}
	}

	return out, func() { _ = out.Close() }
}

func (step nativeStep) openBrowser(url string) error {
	return step.bash(`taito::open_browser "$1"`, url)
}

// onHost runs a shell script on the host, outside the Taito container.
func (step nativeStep) onHost(script string) error {
	return step.bash(`taito::execute_on_host_fg "$1"`, script)
}

// pause prints lines, such as "Press enter when done", and waits for a line
// of input.
func (step nativeStep) pause(lines ...string) {
	step.println(lines...)
	step.readLine()
}

// guideBrowser prints intro, which ends with a "Press enter to open"
// prompt, waits for a line of input and opens url on the host.
func (step nativeStep) guideBrowser(url string, intro ...string) error {
	step.pause(intro...)
	return step.openBrowser(url)
}

// onHostRun runs a command on the host, telling first what it runs. The
// host script stops when the command fails.
func (step nativeStep) onHostRun(args ...string) error {
	line := process.QuoteArgs(args)

	return step.onHost(
		"\n  set -e\n  echo " + process.Quote("Running '"+line+"'") + "\n  " + line + "\n",
	)
}
