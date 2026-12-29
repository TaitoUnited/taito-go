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

// Apply writes the file with the declaration. It refuses a file that has
// changed since the edit was made, which it would otherwise overwrite.
func (edit SecretEdit) Apply() error { return replaceFile(edit.Path, edit.Before, edit.After) }

// Revert writes the file as it was before Apply, unless it has changed
// since.
func (edit SecretEdit) Revert() error { return replaceFile(edit.Path, edit.After, edit.Before) }

// replaceFile replaces the contents of the file at path, which must be
// expected, with data. It writes a file beside it and renames that over
// it, so that the file is never half written, and keeps its mode.
func replaceFile(path string, expected, data []byte) error {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}

	info, err := os.Stat(path)

	if err != nil {
		return err
	}

	current, err := os.ReadFile(path)

	if err != nil {
		return err
	}

	if !bytes.Equal(current, expected) {
		return errors.New(
			"the file changed while the command ran; nothing was written, run it again",
		)
	}

	temporary, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")

	if err != nil {
		return err
	}

	defer os.Remove(temporary.Name())

	if _, err = temporary.Write(data); err == nil {
		err = temporary.Chmod(info.Mode().Perm())
	}

	if closing := temporary.Close(); err == nil {
		err = closing
	}

	if err == nil {
		err = os.Rename(temporary.Name(), path)
	}

	if err != nil {
		return err
	}

	return nil
}

// plainSecretName matches the names that YAML reads as a plain key.
var plainSecretName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9._-]*$`)

// plainKey tells whether YAML reads name, unquoted, as a string key: not
// true, null or the like, which other tools read as another type.
func plainKey(name string) bool {
	var node yaml.Node

	if !plainSecretName.MatchString(name) || yaml.Unmarshal([]byte(name), &node) != nil {
		return false
	}

	return len(node.Content) == 1 && node.Content[0].ShortTag() == "!!str" &&
		!slices.Contains([]string{"y", "n", "yes", "no", "on", "off"}, strings.ToLower(name))
}

// secretsFile returns the file that holds the secrets section of the
// project whose taito.yaml is at path: taito.yaml when it has the section,
// and otherwise the part .taito/secrets.yaml when the project has one,
// which may hold secretDefaults alone. A project in the home directory has
// no parts, as the directory of the user's own files has the same name.
func secretsFile(path string) string {
	var top map[string]yaml.Node

	if data, err := os.ReadFile(path); err == nil && yaml.Unmarshal(data, &top) == nil {
		if _, found := top[secretsKey]; found {
			return path
		}
	}

	directory := filepath.Join(filepath.Dir(path), PartsDirectory)

	if home, err := os.UserHomeDir(); err == nil &&
		sameFile(directory, filepath.Join(home, PartsDirectory)) {
		return path
	}

	for _, extension := range partExtensions {
		part := filepath.Join(directory, secretsKey+extension)

		if _, err := os.Stat(part); err == nil {
			return part
		}
	}

	return path
}

// DeclareSecret returns the edit that adds the secret name, with its
// type and length if any, to the secrets section of the project whose
// taito.yaml is at path. It inserts lines after the last secret and
// leaves the rest of the file as it is written, comments and all. The
// section is in the part .taito/secrets.yaml when the project has one,
// and otherwise in taito.yaml, where the edit adds it when it is missing.
func DeclareSecret(path, name string, generate *SecretGenerate) (SecretEdit, error) {
	if strings.TrimSpace(name) == "" || strings.ContainsAny(name, " \t\n:#") ||
		strings.HasPrefix(name, ".") || strings.HasSuffix(name, ".") {
		return SecretEdit{}, fmt.Errorf(
			"secret name %q: use letters, digits, '.', '_' and '-'",
			name,
		)
	}

	target := secretsFile(path)
	before, err := os.ReadFile(target)

	if err != nil {
		return SecretEdit{}, fmt.Errorf("read the configuration: %w", err)
	}

	var document yaml.Node

	if err := yaml.Unmarshal(before, &document); err != nil {
		return SecretEdit{}, fmt.Errorf("%s: %w", target, err)
	}

	// The lines that the edit adds end as those of the file do.
	eol := "\n"

	if bytes.Contains(before, []byte("\r\n")) {
		eol = "\r\n"
	}

	lines := strings.SplitAfter(string(before), "\n")

	if last := len(lines) - 1; lines[last] == "" {
		lines = lines[:last]
	} else {
		lines[last] += eol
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

	// A new section goes before the marker that ends the document.
	for at > 0 && strings.HasPrefix(lines[at-1], "...") {
		at--
	}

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
			// secrets: null gives way to a block, as secrets: alone does.
			if value.Value != "" && value.Line == key.Line {
				line := lines[key.Line-1]
				lines[key.Line-1] = line[:value.Column-1] + line[value.Column-1+len(value.Value):]
				lines[key.Line-1] = strings.TrimRight(lines[key.Line-1], " \t\r\n") + eol
			}
		case value.Kind == yaml.MappingNode && len(value.Content) == 0 && value.Line == key.Line:
			// secrets: {} gives way to a block.
			lines[key.Line-1] = strings.Replace(lines[key.Line-1], "{}", "", 1)
			lines[key.Line-1] = strings.TrimRight(lines[key.Line-1], " \t\r\n") + eol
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

		if at > 0 && strings.TrimSpace(lines[at-1]) != "" {
			added = "\n" + added
		}
	}

	edit.Lines = strings.TrimPrefix(added, "\n")
	added = strings.ReplaceAll(added, "\n", eol)
	after := slices.Concat(lines[:at], []string{added}, lines[at:])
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

	return trimmed == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "...")
}

// secretLines are the lines of the entry of a secret, indented by indent
// spaces: its type alone, or a mapping when it has a length too.
func secretLines(name string, generate *SecretGenerate, indent int) string {
	pad := strings.Repeat(" ", indent)
	key := name

	if !plainKey(name) {
		key = strconv.Quote(name)
	}

	switch {
	case generate == nil:
		return pad + key + ": {}\n"
	case generate.Length <= 0:
		return pad + key + ": " + generate.Type + "\n"
	}

	step := strings.Repeat(" ", max(indent, 2))

	return pad + key + ":\n" +
		pad + step + "type: " + generate.Type + "\n" +
		pad + step + "length: " + strconv.Itoa(generate.Length) + "\n"
}
