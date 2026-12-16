package cli

import (
	"errors"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/prompt"
	"github.com/TaitoUnited/taito-go/internal/ui"
	"github.com/TaitoUnited/taito-go/pkg/ext"
)

// question is a yes or no question for the person running taito.
type question struct {
	text string
	// yes is the answer for an empty answer, the end of input and CI/CD.
	yes bool
	// terminal requires stdin to be a terminal and a person: without one,
	// and in CI/CD, cmd fails with a usage error that asks for --yes.
	terminal bool
	// mark is a part of text to show in the warning colour.
	mark string
}

// ask asks q on stderr and reads the answer from stdin.
func (app *App) ask(cmd *cobra.Command, q question) (bool, error) {
	if q.terminal && !stdinIsTerminal(app.Stdin) {
		return false, usageErrorf(cmd, "pass --yes to confirm when stdin is not a terminal")
	}

	// CI/CD answers no question that needs a person, even on a terminal.
	if q.terminal && ciMode() {
		return false, usageErrorf(cmd, "pass --yes to confirm in CI/CD")
	}

	if ciMode() {
		return q.yes, nil
	}

	options := "[y/N]"

	if q.yes {
		options = "[Y/n]"
	}

	if err := ui.Write(
		app.Stderr,
		ui.Question{Text: q.text, Choices: options, Mark: q.mark},
	); err != nil {
		return false, err
	}

	// Read only the answer, leaving the rest of stdin to later reads.
	answer, err := prompt.ReadLineContext(cmd.Context(), app.Stdin)

	if err != nil && !errors.Is(err, io.EOF) {
		return false, err
	}

	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "":
		return q.yes, nil
	case "y", "yes":
		return true, nil
	default:
		return false, nil
	}
}

// stdinIsTerminal reports whether stdin is a terminal; tests replace it.
var stdinIsTerminal = func(stdin io.Reader) bool { return process.IsTerminal(stdin) }

// errCancelled ends a command whose change the user declined, with the
// status of the cancelled commands of the runtime.
var errCancelled = process.ExitStatus(130)

// confirmChange asks whether to make a change that --yes would confirm. A
// declined change prints Cancelled and returns errCancelled.
func (app *App) confirmChange(cmd *cobra.Command, change string) error {
	confirmed, err := app.ask(cmd, question{text: change + "?", terminal: true})

	if err != nil || confirmed {
		return err
	}

	_ = ui.Write(app.Stderr, ui.Status{Tone: ui.Warn, Text: "Cancelled"})

	return errCancelled
}

// ciMode reports whether the step runs in CI/CD, from the step context or
// the legacy environment.
func ciMode() bool {
	if context, err := ext.ReadContext(); err == nil {
		return context.Options.CI
	}

	return os.Getenv("taito_mode") == "ci"
}
