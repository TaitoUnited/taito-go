package process

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
)

// Tool runs one command-line program, such as kubectl or aws, with the
// same leading arguments, directory, environment, runner and streams. The
// clients of the tool packages build one instead of repeating that
// plumbing. A nil Runner runs real commands.
type Tool struct {
	// Name is the program to run.
	Name string
	// Args come before the arguments of every command, such as the global
	// options of a cloud CLI.
	Args        []string
	Directory   string
	Environment []string
	// Inherited is added to every command as Command.Inherited: variables
	// taken over from the caller, which traces leave out.
	Inherited []string
	// Unset is added to every command as Command.Unset: variables of the
	// environment of taito that the tool must not see.
	Unset  []string
	Runner Runner
	// Streams connect the commands that Run starts.
	Streams IO
}

// With returns a copy of tool with args added to its leading arguments.
func (tool Tool) With(args ...string) Tool {
	tool.Args = slices.Concat(tool.Args, args)
	return tool
}

// Command returns the command that runs the tool with args. Its label
// names the program and the leading words of args, so that step summaries
// skip the global options.
func (tool Tool) Command(args ...string) Command {
	return Command{
		Directory:   tool.Directory,
		Arguments:   slices.Concat([]string{tool.Name}, tool.Args, args),
		Environment: slices.Clone(tool.Environment),
		Inherited:   slices.Clone(tool.Inherited),
		Unset:       slices.Clone(tool.Unset),
		Label:       label(tool.Name, args),
	}
}

// Run runs the tool with args, connected to its streams.
func (tool Tool) Run(ctx context.Context, args ...string) error {
	return tool.RunCommand(ctx, tool.Command(args...))
}

// RunCommand runs a command built with Command, connected to the streams.
func (tool Tool) RunCommand(ctx context.Context, command Command) error {
	return Use(tool.Runner).Run(ctx, command, tool.Streams)
}

// RunLogged runs a command built with Command with its stdout and stderr
// going to log, such as a verbose log that is usually discarded. When the
// command fails, its stderr is attached to the error all the same.
func (tool Tool) RunLogged(ctx context.Context, command Command, log io.Writer) error {
	var stderr bytes.Buffer

	tool.Streams.Stdout, tool.Streams.Stderr = log, io.MultiWriter(log, &stderr)
	err := tool.RunCommand(ctx, command)

	if failure := (*Error)(nil); errors.As(err, &failure) && len(failure.Stderr) == 0 {
		failure.Stderr = stderr.Bytes()
	}

	return err
}

// Output runs the tool with args and returns its stdout. Its stderr is
// captured into the error, where StderrContains can classify it.
func (tool Tool) Output(ctx context.Context, args ...string) ([]byte, error) {
	return tool.OutputCommand(ctx, tool.Command(args...))
}

// OutputCommand is Output for a command built with Command.
func (tool Tool) OutputCommand(ctx context.Context, command Command) ([]byte, error) {
	return Use(tool.Runner).Output(ctx, command, nil)
}

// Succeeds reports whether the tool exits successfully with args. It suits
// probes such as "is there an active login".
func (tool Tool) Succeeds(ctx context.Context, args ...string) bool {
	_, err := tool.Output(ctx, args...)
	return err == nil
}

// Decode runs the tool with args and decodes its JSON output into v.
func (tool Tool) Decode(ctx context.Context, v any, args ...string) error {
	return tool.DecodeCommand(ctx, tool.Command(args...), v)
}

// DecodeCommand is Decode for a command built with Command.
func (tool Tool) DecodeCommand(ctx context.Context, command Command, v any) error {
	output, err := tool.OutputCommand(ctx, command)

	if err != nil {
		return err
	}

	if err := json.Unmarshal(output, v); err != nil {
		return fmt.Errorf("decode the output of %s: %w", Summary(command), err)
	}

	return nil
}
