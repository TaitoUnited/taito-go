package bridge

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/TaitoUnited/taito-go/internal/secret"
)

// runSecretFile saves standard input as a secret file: directory, name and
// format, literal or file.
func runSecretFile(input io.Reader, args []string) error {
	if len(args) != 3 || (args[2] != "literal" && args[2] != "file") {
		return errors.New("secret export needs a directory, name, and format")
	}

	return writeSecretFile(args[0], args[1], input, args[2] == "literal")
}

// runSecretEnvironment saves secret values as Bash exports: project
// directory and name filter.
func runSecretEnvironment(args []string) error {
	if len(args) != 2 || args[0] == "" {
		return errors.New("secret environment export needs a project and filter")
	}

	return saveSecretEnvironment(os.Getenv, args[0], args[1])
}

// saveSecretEnvironment saves the values of the secrets whose name contains
// filter to tmp/secrets/taito-secrets of the project as Bash exports.
func saveSecretEnvironment(getenv func(string) string, project, filter string) error {
	directory := filepath.Join(project, "tmp", "secrets")

	return secret.WriteFile(directory, "taito-secrets", func(out io.Writer) error {
		for _, s := range secretValues(getenv, filter) {
			if _, err := fmt.Fprintf(
				out,
				"export secret_value_%d=%s;\n",
				s.index,
				singleQuote(s.value),
			); err != nil {
				return err
			}
		}

		return nil
	})
}
