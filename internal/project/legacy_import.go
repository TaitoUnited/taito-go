package project

import (
	"fmt"
	"os"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v3"
)

var legacyAssignment = regexp.MustCompile(`^[ \t]*(?:export[ \t]+)?([a-zA-Z_][a-zA-Z0-9_]*)=`)

var environmentGuard = regexp.MustCompile(
	`^:[ \t]+"\$\{[a-zA-Z_][a-zA-Z0-9_]*:\?\}"[ \t]*(?:#.*)?$`,
)

type ImportNote struct {
	Line    int
	Name    string
	Problem string
}

// ImportLegacy drafts YAML from standalone literal assignments. When syntax
// could change which later assignments execute, the rest is left for review.
func ImportLegacy(path string) ([]byte, []ImportNote, error) {
	data, err := os.ReadFile(path)

	if err != nil {
		return nil, nil, fmt.Errorf("read legacy configuration: %w", err)
	}

	draft := struct {
		Version int          `yaml:"version"`
		Zone    *Zone        `yaml:"zone,omitempty"`
		Legacy  LegacyConfig `yaml:"legacy"`
	}{Version: 1, Legacy: LegacyConfig{Variables: map[string]string{}}}

	var notes []ImportNote

	input, line := strings.ReplaceAll(string(data), "\r\n", "\n"), 1

	for input != "" {
		start := line
		statement, rest, _ := strings.Cut(input, "\n")
		trimmed := strings.TrimSpace(statement)
		match := legacyAssignment.FindStringSubmatchIndex(statement)

		if trimmed == "" || strings.HasPrefix(trimmed, "#") ||
			environmentGuard.MatchString(trimmed) {
			input, line = rest, line+1
			continue
		}

		if match == nil {
			notes = append(
				notes,
				ImportNote{
					Line:    line,
					Problem: "review this command and the remainder of the file manually",
				},
			)

			break
		}

		name := statement[match[2]:match[3]]
		value, next, expanded := legacyLiteral(input[match[1]:])

		if next < 0 {
			notes = append(
				notes,
				ImportNote{
					Line:    line,
					Name:    name,
					Problem: "review this assignment and the remainder of the file manually",
				},
			)

			break
		}

		next += match[1]
		line += strings.Count(input[:next], "\n")
		input = input[next:]

		if expanded {
			switch name {
			case "taito_project":
				draft.Legacy.Project = ""
			case "taito_organization":
				draft.Legacy.Organization = ""
			case "taito_plugins":
				draft.Legacy.Plugins = nil
			default:
				delete(draft.Legacy.Variables, name)
			}

			notes = append(
				notes,
				ImportNote{
					Line:    start,
					Name:    name,
					Problem: "translate the variable expansion to an environment override or task",
				},
			)

			continue
		}

		switch name {
		case "taito_project":
			if value == "" || ValidName(value) {
				draft.Legacy.Project = value
			} else {
				notes = append(
					notes,
					ImportNote{Line: start, Name: name, Problem: "invalid project name"},
				)
			}
		case "taito_organization":
			draft.Legacy.Organization = value
		case "taito_plugins":
			draft.Legacy.Plugins = nil

			for _, plugin := range strings.Fields(value) {
				if legacyPlugin.MatchString(plugin) {
					draft.Legacy.Plugins = append(draft.Legacy.Plugins, plugin)
				} else {
					notes = append(
						notes,
						ImportNote{
							Line:    start,
							Name:    name,
							Problem: "review unsupported plugin entries",
						},
					)
				}
			}
		case "taito_version":
			if value != "1" {
				notes = append(
					notes,
					ImportNote{
						Line:    start,
						Name:    name,
						Problem: "review legacy version differences",
					},
				)
			}
		default:
			if LegacyVariable(name) && !strings.ContainsRune(value, 0) && !credentialSetting(name) {
				draft.Legacy.Variables[name] = value
			} else {
				notes = append(
					notes,
					ImportNote{Line: start, Name: name, Problem: "review this setting manually"},
				)
			}
		}
	}

	draft.Zone = zoneFromVariables(draft.Legacy.Variables)
	result, err := yaml.Marshal(draft)

	return SpaceSections(result), notes, err
}

func credentialSetting(name string) bool {
	if strings.HasSuffix(name, "_hint") || strings.HasSuffix(name, "_file") ||
		strings.HasSuffix(name, "_env") {
		return false
	}

	return strings.Contains(name, "_password") || strings.HasSuffix(name, "_token") ||
		strings.HasSuffix(name, "_private_key")
}

var simpleExpansion = regexp.MustCompile(`^\$(?:[a-zA-Z_][a-zA-Z0-9_]*|\{[a-zA-Z_][a-zA-Z0-9_]*\})`)

// legacyLiteral reads a shell word and its trailing comment. It recognizes
// simple references so they can be reported without evaluating them.
func legacyLiteral(input string) (string, int, bool) {
	var value strings.Builder
	var quote byte
	var expanded bool

	for i := 0; i < len(input); i++ {
		ch := input[i]

		switch {
		case quote != 0 && ch == quote:
			quote = 0
		case quote == '\'':
			value.WriteByte(ch)
		case quote == 0 && (ch == '\'' || ch == '"'):
			quote = ch
		case ch == '\\':
			if i+1 == len(input) {
				return "", -1, false
			}

			next := input[i+1]

			if quote == 0 || strings.ContainsRune("\\\"`$\n", rune(next)) {
				i++

				if next != '\n' {
					value.WriteByte(next)
				}
			} else {
				value.WriteByte(ch)
			}
		case ch == '$':
			size := len(simpleExpansion.FindString(input[i:]))

			if size == 0 {
				return "", -1, false
			}

			i += size - 1
			expanded = true
		case ch == '`' || ch == 0:
			return "", -1, false
		case quote == 0 && (ch == ' ' || ch == '\t' || ch == '\n'):
			end := i

			for end < len(input) && (input[end] == ' ' || input[end] == '\t') {
				end++
			}

			if end == len(input) {
				return value.String(), end, expanded
			}

			if input[end] != '\n' && input[end] != '#' {
				return "", -1, false
			}

			newline := strings.IndexByte(input[end:], '\n')

			if newline < 0 {
				return value.String(), len(input), expanded
			}

			return value.String(), end + newline + 1, expanded
		case quote == 0 && strings.ContainsRune("();<>|&~", rune(ch)):
			return "", -1, false
		default:
			value.WriteByte(ch)
		}
	}

	if quote != 0 {
		return "", -1, false
	}

	return value.String(), len(input), expanded
}

// LegacySetting returns the value of the last literal, single-line
// assignment to name in a taito-config.sh file. It reports false when the
// file does not assign name or the value is not a literal.
func LegacySetting(path, name string) (string, bool, error) {
	data, err := os.ReadFile(path)

	if err != nil {
		return "", false, fmt.Errorf("read legacy configuration: %w", err)
	}

	value, found := "", false

	for _, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		match := legacyAssignment.FindStringSubmatchIndex(line)

		if match == nil || line[match[2]:match[3]] != name {
			continue
		}

		literal, next, expanded := legacyLiteral(line[match[1]:] + "\n")
		value, found = literal, next >= 0 && !expanded
	}

	return value, found, nil
}
