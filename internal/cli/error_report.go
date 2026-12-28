package cli

import (
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/process"
)

// The kinds of a failed command, for --output json.
const (
	// errorUsage is a command line that is wrong: exit status 2.
	errorUsage = "usage"
	// errorConfiguration is a taito.yaml that does not load, or that lacks
	// what the command needs.
	errorConfiguration = "configuration"
	// errorTool is an external command that failed. Its own output tells
	// why.
	errorTool = "tool"
	// errorCancelled is a confirmation that was declined, and
	// errorInterrupted a signal that ended the command.
	errorCancelled   = "cancelled"
	errorInterrupted = "interrupted"
	// errorDenied is a command that the policy for AI agents refuses, and
	// errorApproval one that a person has to approve: exit status 77.
	errorDenied   = "denied"
	errorApproval = "approval"
	// errorOther is any other failure.
	errorOther = "error"
)

// configurationError marks an error of the configuration of the project.
type configurationError struct{ err error }

func (err configurationError) Error() string { return err.err.Error() }
func (err configurationError) Unwrap() error { return err.err }

// configuration marks err, when it is one, as an error of the
// configuration.
func configuration(err error) error {
	var usage UsageError

	if err == nil || errors.As(err, &usage) {
		return err
	}

	return configurationError{err}
}

// errorReport is a failed command as data: what --output json prints on
// stderr in place of the message.
type errorReport struct {
	Error errorDetails `json:"error"`
}

type errorDetails struct {
	// Kind is usage, configuration, tool, cancelled, interrupted or error.
	Kind string `json:"kind"`
	// Message is the message that the command would print, or empty when
	// an external command failed and its own output tells why.
	Message string `json:"message"`
	// Hint is what to do next, when Taito knows.
	Hint string `json:"hint,omitempty"`
	// Command is the command whose usage is wrong.
	Command string `json:"command,omitempty"`
	// Step is the step of a command with several that failed.
	Step *errorStep `json:"step,omitempty"`
	// ExitStatus is the exit status of the command.
	ExitStatus int `json:"exitStatus"`
}

type errorStep struct {
	Index   int    `json:"index"`
	Total   int    `json:"total"`
	Command string `json:"command"`
}

// reportError describes err, the error that a command failed with.
func reportError(err error) errorReport {
	code, message := exitStatus(err)
	details := errorDetails{Kind: errorOther, Message: message, ExitStatus: code}

	var (
		usage       UsageError
		interrupted process.Interrupted
		config      configurationError
		step        *process.StepError
		child       *exec.ExitError
		status      interface{ ExitCode() int }
		refusal     agentRefusal
	)

	switch {
	case errors.As(err, &refusal):
		details.Kind, details.Message, details.Hint = refusal.kind, refusal.message, refusal.hint
	case errors.As(err, &usage):
		details.Kind, details.Command = errorUsage, usage.Command
		details.Message = usage.Err.Error()
		details.Hint = "Run '" + usage.Command + " --help' for usage."
	case errors.As(err, &interrupted):
		details.Kind = errorInterrupted
	case errors.Is(err, errCancelled):
		details.Kind = errorCancelled
	case errors.As(err, &step):
		details.Kind = errorTool
		details.Step = &errorStep{
			Index: step.Index, Total: step.Total, Command: process.Summary(step.Command),
		}
	case errors.As(err, &child), errors.As(err, &status):
		details.Kind = errorTool
	case errors.As(err, &config):
		details.Kind = errorConfiguration
	}

	if hint := toolHint(err); hint != "" && details.Hint == "" {
		details.Message = strings.TrimSuffix(details.Message, "\n"+hint)
		details.Hint = hint
	}

	if details.Kind == errorConfiguration {
		details.Hint = "Run '" + rootName + " config validate' to check the configuration."
	}

	return errorReport{Error: details}
}

// errorsVariable asks for errors as JSON with the value json, for the
// commands that do not take --output json.
const errorsVariable = "TAITO_ERRORS"

// jsonErrors tells whether a failed command prints its error as JSON.
func jsonErrors(app *App, args []string, getenv func(string) string) bool {
	return app.jsonOutput() || wantsJSON(args) || getenv(errorsVariable) == "json"
}

// wantsJSON tells whether the command line args asks for --output json,
// for a command that failed before its options were read.
func wantsJSON(args []string) bool {
	for index, arg := range args {
		switch {
		case arg == "--":
			return false
		case arg == "--output=json", arg == "-o=json", arg == "-ojson":
			return true
		case (arg == "--output" || arg == "-o") && index+1 < len(args):
			return args[index+1] == "json"
		}
	}

	return false
}

// resultFailure is the exit status of a command that printed what failed
// as its JSON result, such as config validate of a taito.yaml with
// mistakes: no error follows it on stderr.
type resultFailure struct{ process.ExitStatus }

// writeFailure prints the error that a command failed with on out: as one
// line of JSON with --output json, and as a message otherwise. An error
// without a message, such as that of an external command whose own output
// tells why it failed, prints nothing as text.
func writeFailure(out io.Writer, err error, asJSON bool, text func(message string)) int {
	var printed resultFailure

	// The command printed the failure as its result, on stdout.
	if asJSON && errors.As(err, &printed) {
		return printed.ExitCode()
	}

	report := reportError(err)

	if asJSON {
		_ = json.NewEncoder(out).Encode(report)

		return report.Error.ExitStatus
	}

	// exitStatus adds the usage hint to the message of a usage error.
	if _, message := exitStatus(err); message != "" {
		text(message)
	}

	return report.Error.ExitStatus
}
