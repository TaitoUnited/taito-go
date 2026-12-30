package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/TaitoUnited/taito-go/internal/ops"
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

// questionError is the refusal of a command whose tool would ask an AI
// agent a question that it cannot answer.
type questionError struct{ error }

func (err questionError) Unwrap() error { return err.error }

// refuseTerraformQuestion fails before anything runs when a terraform
// command of commands would ask an AI agent for a confirmation without a
// terminal: Terraform would plan first, and then fail or wait for an
// answer that does not come. A script may still pipe the answer. A plan
// of the agent's own says what the run needs, and the plan that Taito
// makes to ask a person for an approval fails, so that no approval is
// spent on a run that stops here.
func (app *App) refuseTerraformQuestion(cmd *cobra.Command, commands []process.Command) error {
	action := ops.TerraformAsks(commands)

	if action == "" {
		return nil
	}

	if agent, _ := agentDetected(environ()); !agent {
		return nil
	}

	// Only --yes answers for a command that has it: an option of the module
	// would take the confirmation away from everyone.
	option := "add -auto-approve to the " + action + "Options of the module"

	if cmd.Flags().Lookup("yes") != nil {
		option = "pass --yes"
	}

	switch {
	case app.plan && app.nested:
		if !app.unanswered {
			return nil
		}
	case app.plan:
		if !stdinIsTerminal(app.Stdin) {
			writeNote(
				app.Stderr, ui.Warn,
				"Without a terminal, an AI agent cannot answer the confirmation of terraform %s: "+
					"to run this, %s, and plan it with the same options.",
				action, option,
			)
		}

		return nil
	case stdinIsTerminal(app.Stdin):
		return nil
	}

	return questionError{
		usageErrorf(
			cmd,
			"terraform %s asks for a confirmation, which an AI agent cannot answer without a terminal: %s",
			action,
			option,
		),
	}
}

// stdinWait is how long an AI agent may take to give the first byte of a
// value on stdin.
var stdinWait = time.Minute

// readPiped reads all of in, the standard input that carries a value. For
// an AI agent it fails when nothing arrives in stdinWait: the shells of
// agent programs often leave stdin open and empty, and the command would
// wait for ever. instead names the option that gives the value otherwise.
func (app *App) readPiped(ctx context.Context, in io.Reader, instead string) ([]byte, error) {
	if agent, _ := agentDetected(environ()); !agent || in != app.Stdin || stdinIsTerminal(in) {
		return io.ReadAll(in)
	}

	type result struct {
		data []byte
		err  error
	}

	first, done := make(chan struct{}), make(chan result, 1)

	go func() {
		buffer := make([]byte, 4096)
		count, err := in.Read(buffer)

		close(first)

		if err != nil {
			if errors.Is(err, io.EOF) {
				err = nil
			}

			done <- result{buffer[:count], err}

			return
		}

		rest, err := io.ReadAll(in)

		done <- result{append(buffer[:count], rest...), err}
	}()

	select {
	case <-first:
		read := <-done

		return read.data, read.err
	case <-ctx.Done():
		return nil, context.Cause(ctx)
	case <-time.After(stdinWait):
		return nil, fmt.Errorf(
			"no value arrived on stdin in %s: pipe the value to the command, or give it with %s",
			stdinWait, instead,
		)
	}
}
