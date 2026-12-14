package bridge

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/process"
)

// defaultSecretSource returns the environment whose secrets are the
// default values of env: stag for prod, prod for stag, and dev for the
// rest.
func defaultSecretSource(env string) string {
	switch base := environmentBase(env); {
	case base == "prod":
		return "stag"
	case base == "stag":
		return "prod"
	case env != "dev":
		return "dev"
	default:
		return ""
	}
}

// fetchDefaultSecrets reads the secrets of another environment into
// default_secret_value_N, which the secret prompts offer as defaults.
func (step nativeStep) fetchDefaultSecrets() error {
	for _, variable := range step.environ() {
		if strings.HasPrefix(variable, "default_secret_value_") {
			step.println("Not fetching secret defaults. Secret defaults already exist.")
			return nil
		}
	}

	env := step.getenv("taito_env")
	source := defaultSecretSource(env)

	if source == "" || !listed(step.getenv("taito_environments"), source) {
		step.println("Not fetching secret defaults for " + env + " environment")
		return nil
	}

	if err := step.require("taito_project_path"); err != nil {
		return err
	}

	file := filepath.Join(step.getenv("taito_project_path"), "tmp", "secrets", "taito-secrets")
	step.println("Getting default secret values from " + source + " environment")

	_ = os.Remove(file)

	defer os.Remove(file)

	// Without the key the source environment may be unreachable, which
	// the missing file reports below.
	if err := step.tolerated(step.bash(`taito::add_ssh_key true`)); err != nil {
		return err
	}

	command := process.New("", "taito", "-q", "secret-show:"+source, "--save-as-taito-secrets")
	command.Environment = append(command.Environment, "taito_command_context=default-secrets")
	// Accept every confirmation.
	command.Stdin = strings.NewReader(strings.Repeat("y\n", 100))
	// A failure leaves the defaults empty, like a missing file.
	if err := step.tolerated(step.run(command)); err != nil {
		return err
	}

	data, err := os.ReadFile(file)

	if err != nil {
		line := "----------------------------------------------------------------"
		step.println(line, "Warning: No default values found from "+source+" environment.",
			"Maybe you should authenticate with '"+commandName()+" auth:"+source+"'.", line)

		return nil
	}

	values, err := parseSecretExports(string(data))

	if err != nil {
		step.println("Warning: Could not read the default values: " + err.Error())
		return nil
	}

	for name, value := range values {
		step.set("default_"+name, value)
	}

	step.println("Default values were read successfully")

	return nil
}

// parseSecretExports reads the export NAME='VALUE'; lines that
// --save-as-taito-secrets writes.
func parseSecretExports(text string) (map[string]string, error) {
	values := map[string]string{}

	for text = strings.TrimLeft(text, " \n"); text != ""; text = strings.TrimLeft(text, " \n") {
		rest, ok := strings.CutPrefix(text, "export ")

		if !ok {
			return nil, errors.New("unexpected secret export line")
		}

		name, rest, ok := strings.Cut(rest, "='")

		if !ok || name == "" || strings.ContainsAny(name, " \n") {
			return nil, errors.New("unexpected secret export line")
		}

		var value strings.Builder

		for {
			end := strings.IndexByte(rest, '\'')

			if end < 0 {
				return nil, fmt.Errorf("unterminated value of %s", name)
			}

			value.WriteString(rest[:end])
			rest = rest[end+1:]

			if after, quoted := strings.CutPrefix(rest, `\''`); quoted {
				value.WriteByte('\'')

				rest = after

				continue
			}

			break
		}

		values[name] = value.String()
		text = strings.TrimPrefix(rest, ";")
	}

	return values, nil
}
