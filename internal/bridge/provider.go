package bridge

import (
	"errors"
	"fmt"
	"io"

	"github.com/TaitoUnited/taito-cli/internal/process"
	"github.com/TaitoUnited/taito-cli/internal/secret/generate"
)

// RunProvider runs a Go provider command of the Bash helper library: the
// provider name, the operation and its arguments.
func RunProvider(streams process.IO, args []string) error {
	if len(args) < 2 {
		return errors.New("unknown Go provider command")
	}

	switch args[0] {
	case "secret":
		return runSecretOutput(streams.Stdout, args[1:])
	case "secret-file":
		return runSecretFile(streams.Stdin, args[1:])
	case "secret-environment":
		return runSecretEnvironment(args[1:])
	case "generate":
		return runGenerate(streams.Stdout, args[1:])
	default:
		return errors.New("unknown Go provider command")
	}
}

// runGenerate prints a random string [LENGTH], words [COUNT] or uuid.
func runGenerate(out io.Writer, args []string) error {
	value, err := generate.Random(args[0], args[1:])

	if err != nil {
		return err
	}

	_, err = fmt.Fprintln(out, value)

	return err
}
