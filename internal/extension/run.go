package extension

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-cli/internal/process"
	"github.com/TaitoUnited/taito-cli/pkg/ext"
)

// Invocation runs an extension executable with the step protocol.
type Invocation struct {
	// Command is the command line, with its working directory and extra
	// environment. TAITO_CONTEXT and TAITO_OUTPUT are added.
	Command process.Command
	Context ext.Invocation
}

// Run runs the invocation and returns the outputs of the step.
func Run(ctx context.Context, runner process.Runner, streams process.IO, invocation Invocation) ([]ext.Output, error) {
	directory, err := os.MkdirTemp("", "taito-step-")

	if err != nil {
		return nil, err
	}

	defer os.RemoveAll(directory)

	invocation.Context.Protocol = ext.ProtocolVersion
	data, err := json.Marshal(invocation.Context)

	if err != nil {
		return nil, err
	}

	contextFile := filepath.Join(directory, "context.json")
	outputFile := filepath.Join(directory, "output.jsonl")

	if err := os.WriteFile(contextFile, data, 0o600); err != nil {
		return nil, err
	}

	if err := os.WriteFile(outputFile, nil, 0o600); err != nil {
		return nil, err
	}

	command := invocation.Command
	command.Environment = append(slices.Clone(command.Environment),
		ext.ContextVariable+"="+contextFile, ext.OutputVariable+"="+outputFile)

	if err := process.Use(runner).Run(ctx, command, streams); err != nil {
		return nil, err
	}

	output, err := os.Open(outputFile)

	if err != nil {
		return nil, err
	}

	defer output.Close()

	return ext.ParseOutputs(output)
}

// Describe returns the one-line plan of an executable: the first line that
// its plan command prints, or its command line.
func Describe(ctx context.Context, runner process.Runner, invocation Invocation, plan []string) string {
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
