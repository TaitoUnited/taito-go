package extension

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/pkg/ext"
)

// Invocation runs an extension executable with the step protocol.
type Invocation struct {
	// Command is the command line, with its working directory and extra
	// environment. TAITO_CONTEXT and TAITO_OUTPUT are added.
	Command process.Command
	Context ext.Invocation
}

// Prepared is an invocation whose context and output files exist: its
// Command runs the executable, Outputs then reads what it wrote, and Close
// removes the files.
type Prepared struct {
	Command   process.Command
	directory string
}

// Prepare writes the context file and an empty output file, and returns
// the command with TAITO_CONTEXT and TAITO_OUTPUT. The caller runs the
// command, which lets a sequence of commands include extension steps, and
// must Close it.
func Prepare(invocation Invocation) (Prepared, error) {
	directory, err := os.MkdirTemp("", "taito-step-")

	if err != nil {
		return Prepared{}, err
	}

	prepared := Prepared{directory: directory}
	invocation.Context.Protocol = ext.ProtocolVersion
	data, err := json.Marshal(invocation.Context)

	if err == nil {
		err = os.WriteFile(prepared.contextFile(), data, 0o600)
	}

	if err == nil {
		err = os.WriteFile(prepared.outputFile(), nil, 0o600)
	}

	if err != nil {
		return Prepared{}, errors.Join(err, os.RemoveAll(directory))
	}

	prepared.Command = invocation.Command
	prepared.Command.Environment = append(
		slices.Clone(prepared.Command.Environment),
		ext.ContextVariable+"="+prepared.contextFile(),
		ext.OutputVariable+"="+prepared.outputFile(),
	)

	return prepared, nil
}

func (prepared Prepared) contextFile() string {
	return filepath.Join(prepared.directory, "context.json")
}

func (prepared Prepared) outputFile() string {
	return filepath.Join(prepared.directory, "output.jsonl")
}

// Outputs reads the outputs that the executable wrote.
func (prepared Prepared) Outputs() ([]ext.Output, error) {
	output, err := os.Open(prepared.outputFile())

	if err != nil {
		return nil, err
	}

	defer output.Close()

	return ext.ParseOutputs(output)
}

// Close removes the context and output files.
func (prepared Prepared) Close() error {
	if prepared.directory == "" {
		return nil
	}

	return os.RemoveAll(prepared.directory)
}

// Run runs the invocation and returns the outputs of the step.
func Run(
	ctx context.Context,
	runner process.Runner,
	streams process.IO,
	invocation Invocation,
) ([]ext.Output, error) {
	prepared, err := Prepare(invocation)

	if err != nil {
		return nil, err
	}

	defer prepared.Close()

	if err := process.Use(runner).Run(ctx, prepared.Command, streams); err != nil {
		return nil, err
	}

	return prepared.Outputs()
}

// Describe returns the one-line plan of an executable: the first line that
// its plan command prints, or its command line.
func Describe(
	ctx context.Context,
	runner process.Runner,
	invocation Invocation,
	plan []string,
) string {
	if len(plan) == 0 {
		return "Run " + process.QuoteArgs(invocation.Command.Arguments)
	}

	invocation.Command.Arguments = plan
	invocation.Context.Options.Plan = true

	var out strings.Builder

	streams := process.IO{Stdin: strings.NewReader(""), Stdout: &out, Stderr: io.Discard}

	if _, err := Run(ctx, runner, streams, invocation); err != nil {
		return "Plan failed: " + err.Error()
	}

	line, _, _ := strings.Cut(strings.TrimSpace(out.String()), "\n")

	return line
}

// SecretEnvPairs splits the secretEnv entries of an executable into variables
// and secret names, in order.
func (executable Executable) SecretEnvPairs() [][2]string {
	pairs := make([][2]string, 0, len(executable.SecretEnv))

	for _, entry := range executable.SecretEnv {
		variable, name, _ := strings.Cut(entry, "=")
		pairs = append(pairs, [2]string{variable, name})
	}

	return pairs
}
