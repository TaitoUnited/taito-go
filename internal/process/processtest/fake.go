// Package processtest provides a recording process.Runner for tests.
package processtest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"syscall"

	"github.com/TaitoUnited/taito-go/internal/process"
)

// Response is a canned result for commands whose arguments start with Prefix.
type Response struct {
	Prefix   []string
	Stdout   string
	Stderr   string
	ExitCode int
	// Interrupted makes the command fail like one that Ctrl-C ended.
	Interrupted bool
	// Respond computes the standard output from the command when set.
	Respond func(process.Command) string
	// once makes the response match a single call only.
	once bool
	used bool
}

// Runner records every command and answers with the first matching
// response. Commands without a response succeed with no output.
type Runner struct {
	mu        sync.Mutex
	Responses []*Response
	Calls     []process.Command
	// Inputs holds what each call read from its Stdin, by call index.
	Inputs map[int]string
}

// On registers a response for commands starting with prefix.
func (runner *Runner) On(prefix ...string) *Response {
	response := &Response{Prefix: prefix}

	runner.mu.Lock()
	defer runner.mu.Unlock()

	runner.Responses = append(runner.Responses, response)

	return response
}

// Returns sets the standard output of a response.
func (response *Response) Returns(stdout string) *Response {
	response.Stdout = stdout
	return response
}

// Fails makes a response exit with code and print stderr.
func (response *Response) Fails(code int, stderr string) *Response {
	response.ExitCode, response.Stderr = code, stderr
	return response
}

// Interrupts makes a response fail like a command that Ctrl-C ended: with
// status 130 and a process.Interrupted error.
func (response *Response) Interrupts() *Response {
	response.ExitCode, response.Interrupted = 130, true
	return response
}

// Once limits a response to a single match.
func (response *Response) Once() *Response {
	response.once = true
	return response
}

func (runner *Runner) Run(_ context.Context, command process.Command, streams process.IO) error {
	response := runner.record(command)

	if response.Stdout != "" && streams.Stdout != nil {
		_, _ = io.WriteString(streams.Stdout, response.Stdout)
	}

	if response.Stderr != "" && streams.Stderr != nil {
		_, _ = io.WriteString(streams.Stderr, response.Stderr)
	}

	return result(command, response, false)
}

func (runner *Runner) Output(
	_ context.Context,
	command process.Command,
	stderr io.Writer,
) ([]byte, error) {
	response := runner.record(command)

	if stderr != nil && response.Stderr != "" {
		_, _ = io.WriteString(stderr, response.Stderr)
	}

	return []byte(response.Stdout), result(command, response, stderr == nil)
}

func (runner *Runner) record(command process.Command) Response {
	// Read stdin before locking: another command of this runner may be
	// feeding it, as through an io.Pipe.
	var input *string

	if command.Stdin != nil {
		data, _ := io.ReadAll(command.Stdin)
		input = new(string(data))
	}

	runner.mu.Lock()
	defer runner.mu.Unlock()

	index := len(runner.Calls)
	runner.Calls = append(runner.Calls, command)

	if input != nil {
		if runner.Inputs == nil {
			runner.Inputs = map[int]string{}
		}

		runner.Inputs[index] = *input
	}

	for _, response := range runner.Responses {
		if response.used || len(command.Arguments) < len(response.Prefix) ||
			!slices.Equal(command.Arguments[:len(response.Prefix)], response.Prefix) {
			continue
		}

		if response.once {
			response.used = true
		}

		answer := *response

		if answer.Respond != nil {
			answer.Stdout = answer.Respond(command)
		}

		return answer
	}

	return Response{}
}

func result(command process.Command, response Response, capture bool) error {
	if response.ExitCode == 0 {
		return nil
	}

	failure := &process.Error{Command: command, Err: ExitError(response.ExitCode)}

	if capture {
		failure.Stderr = []byte(response.Stderr)
	}

	if response.Interrupted {
		return errors.Join(process.Interrupted{Signal: syscall.SIGINT}, failure)
	}

	return failure
}

// ExitError is a fake child exit status.
type ExitError int

func (code ExitError) Error() string { return fmt.Sprintf("exit status %d", int(code)) }
func (code ExitError) ExitCode() int { return int(code) }

// Lines renders the recorded commands, one shell-quoted line per call.
func (runner *Runner) Lines() []string {
	runner.mu.Lock()
	defer runner.mu.Unlock()

	lines := make([]string, len(runner.Calls))

	for i, command := range runner.Calls {
		lines[i] = process.QuoteArgs(command.Arguments)
	}

	return lines
}

// Text renders the recorded commands as a newline-separated string.
func (runner *Runner) Text() string {
	return strings.Join(runner.Lines(), "\n")
}
