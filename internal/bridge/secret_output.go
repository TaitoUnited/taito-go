package bridge

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/TaitoUnited/taito-cli/internal/secret"
)

// runSecretOutput prints secret values for Bash helpers: a show-files
// option and a name filter.
func runSecretOutput(out io.Writer, args []string) error {
	if len(args) != 2 || (args[0] != "true" && args[0] != "false") {
		return errors.New("secret output needs a show-files option and a filter")
	}

	return printSecrets(out, os.Getenv, args[0] == "true", args[1])
}

// printSecrets prints the values of the secrets whose name contains filter,
// like taito::print_secret_values.
func printSecrets(out io.Writer, getenv func(string) string, showFiles bool, filter string) error {
	quiet := getenv("taito_quiet") == "true"

	for _, secret := range secretValues(getenv, filter) {
		data, err := formatSecret(secret.value, secret.method, showFiles)

		if err != nil {
			return fmt.Errorf("decode file secret %q: %w", secret.name, err)
		}

		if !quiet {
			if _, err := fmt.Fprintf(out, "Secret %s:\n", secret.name); err != nil {
				return err
			}
		}

		if _, err := out.Write(data); err != nil {
			return err
		}

		if !quiet {
			if _, err := fmt.Fprintln(out); err != nil {
				return err
			}
		}
	}

	return nil
}

func formatSecret(value, method string, showFiles bool) ([]byte, error) {
	if secret.IsLiteral(method) {
		return []byte(value + "\n"), nil
	}

	plain := strings.HasPrefix(method, "htpasswd-plain")

	if !plain && !showFiles {
		return []byte("FILE\n"), nil
	}

	data, err := base64.StdEncoding.DecodeString(value)

	if err != nil {
		return nil, err
	}

	if plain {
		lines := bytes.Split(data, []byte("\n"))

		for i, line := range lines {
			lines[i] = bytes.Replace(line, []byte("{PLAIN}"), nil, 1)
		}

		data = bytes.Join(lines, []byte("\n"))
	}

	return data, nil
}
