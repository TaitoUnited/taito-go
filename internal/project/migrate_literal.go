package project

import (
	"fmt"
	"os"
	"regexp"
	"strings"
)

// LegacyUserConfigName is the file of a project of the Bash version in
// which a developer kept settings of their own. The Go version does not
// read it: config migrate tells where its settings go.
const LegacyUserConfigName = "taito-user-config.sh"

var legacyAssignment = regexp.MustCompile(`^[ \t]*(?:export[ \t]+)?([a-zA-Z_][a-zA-Z0-9_]*)=`)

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
