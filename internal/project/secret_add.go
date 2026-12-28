package project

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// secretsKey is the section of the secrets.
const secretsKey = "secrets"

// SecretEdit is the edit that declares a secret: the file and its contents
// before and after. The edit adds lines and changes no other.
type SecretEdit struct {
	// Path is the file that holds the secrets section: the part
	// .taito/secrets.yaml, or taito.yaml.
	Path string
	// Lines are the lines of the declaration, as they are added, with the
	// key of the section when the edit adds that too.
	Lines string
	// Before and After are the contents of the file.
	Before, After []byte
}

// Apply writes the file with the declaration.
func (edit SecretEdit) Apply() error { return writeKeepingMode(edit.Path, edit.After) }

// Revert writes the file as it was before Apply.
func (edit SecretEdit) Revert() error { return writeKeepingMode(edit.Path, edit.Before) }

// writeKeepingMode replaces the contents of the file at path.
func writeKeepingMode(path string, data []byte) error {
	mode := os.FileMode(0o644)

	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}

	return os.WriteFile(path, data, mode)
}

// plainSecretName matches the names that YAML reads as a plain string key.
var plainSecretName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9._-]*$`)

// DeclareSecret returns the edit that adds the secret name, with its
// generate setting if any, to the secrets section of the project whose
// taito.yaml is at path. It inserts lines after the last secret and
// leaves the rest of the file as it is written, comments and all. The
// section is in the part .taito/secrets.yaml when the project has one,
// and otherwise in taito.yaml, where the edit adds it when it is missing.
func DeclareSecret(path, name string, generate *SecretGenerate) (SecretEdit, error) {
	if strings.TrimSpace(name) == "" || strings.ContainsAny(name, " \t\n:#") {
		return SecretEdit{}, fmt.Errorf(
			"secret name %q: use letters, digits, '.', '_' and '-'",
			name,
		)
	}

	target := path

	for _, extension := range partExtensions {
		part := filepath.Join(filepath.Dir(path), PartsDirectory, secretsKey+extension)

		if _, err := os.Stat(part); err == nil {
			target = part

			break
		}
	}

	before, err := os.ReadFile(target)

	if err != nil {
		return SecretEdit{}, fmt.Errorf("read the configuration: %w", err)
	}

	var document yaml.Node

	if err := yaml.Unmarshal(before, &document); err != nil {
		return SecretEdit{}, fmt.Errorf("%s: %w", target, err)
	}

	lines := strings.SplitAfter(string(before), "\n")

	if last := len(lines) - 1; lines[last] == "" {
		lines = lines[:last]
	} else {
		lines[last] += "\n"
	}

	root := &yaml.Node{Kind: yaml.MappingNode}

	if len(document.Content) > 0 {
		root = document.Content[0]
	}

	if root.Kind != yaml.MappingNode {
		return SecretEdit{}, fmt.Errorf("%s is not a mapping", target)
	}

	edit := SecretEdit{Path: target, Before: before}
	indent, at, section := 2, len(lines), true

	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value != secretsKey {
			continue
		}

		key, value := root.Content[i], root.Content[i+1]
		section = false

		// The lines of the section end where the next key of the file
		// starts, less the blank lines and comments in front of that key.
		end := len(lines)

		if i+2 < len(root.Content) {
			end = root.Content[i+2].Line - 1
		}

		for end > key.Line && outsideSection(lines[end-1]) {
			end--
		}

		at = end

		switch {
		case value.Kind == yaml.MappingNode && value.Style&yaml.FlowStyle == 0 &&
			len(value.Content) > 0:
			for j := 0; j < len(value.Content); j += 2 {
				if value.Content[j].Value == name {
					return SecretEdit{}, fmt.Errorf(
						"secret %q is already declared in %s",
						name,
						target,
					)
				}
			}

			indent = value.Content[0].Column - 1
		case value.Kind == yaml.ScalarNode && value.Tag == "!!null":
		case value.Kind == yaml.MappingNode && len(value.Content) == 0 && value.Line == key.Line:
			// secrets: {} gives way to a block.
			lines[key.Line-1] = strings.Replace(lines[key.Line-1], "{}", "", 1)
			lines[key.Line-1] = strings.TrimRight(lines[key.Line-1], " \t\r\n") + "\n"
		default:
			return SecretEdit{}, fmt.Errorf(
				"the secrets section of %s is not written as a block of entries; add secret %q by hand",
				target,
				name,
			)
		}
	}

	added := secretLines(name, generate, indent)

	if section {
		added = secretsKey + ":\n" + added

		if len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) != "" {
			added = "\n" + added
		}
	}

	after := slices.Concat(lines[:at], []string{added}, lines[at:])

	edit.Lines = strings.TrimPrefix(added, "\n")
	edit.After = []byte(strings.Join(after, ""))

	// The edit must give the entry and change nothing else.
	var check map[string]yaml.Node

	if err := yaml.Unmarshal(edit.After, &check); err != nil {
		return SecretEdit{}, fmt.Errorf("add secret %q to %s: %w", name, target, err)
	}

	var secrets map[string]yaml.Node

	node := check[secretsKey]

	if err := node.Decode(&secrets); err != nil {
		return SecretEdit{}, fmt.Errorf("add secret %q to %s: %w", name, target, err)
	}

	if _, found := secrets[name]; !found || bytes.Equal(edit.Before, edit.After) {
		return SecretEdit{}, errors.New("could not add secret " + strconv.Quote(name) + " to " +
			target + "; add it by hand")
	}

	return edit, nil
}

// outsideSection tells whether line, which follows a section, is no part
// of it: a blank line, or a comment at the start of the line, which
// belongs to the key after it.
func outsideSection(line string) bool {
	trimmed := strings.TrimSpace(line)

	return trimmed == "" || strings.HasPrefix(line, "#")
}

// secretLines are the lines of the entry of a secret, indented by indent
// spaces, with its generate setting if any.
func secretLines(name string, generate *SecretGenerate, indent int) string {
	pad := strings.Repeat(" ", indent)
	key := name

	if !plainSecretName.MatchString(name) {
		key = strconv.Quote(name)
	}

	if generate == nil {
		return pad + key + ": {}\n"
	}

	step := strings.Repeat(" ", max(indent, 2))
	text := pad + key + ":\n" + pad + step + "generate:\n" +
		pad + step + step + "type: " + generate.Type + "\n"

	if generate.Length > 0 {
		text += pad + step + step + "length: " + strconv.Itoa(generate.Length) + "\n"
	}

	return text
}
