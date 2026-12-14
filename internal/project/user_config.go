package project

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

// LegacyUserConfigName is the file of a Taito CLI 1.x project in which
// each developer overrides settings of the project for themselves. 1.x
// sourced it after the project settings, for every command.
const LegacyUserConfigName = "taito-user-config.sh"

// LegacyUserConfig is what ReadLegacyUserConfig reads of a
// taito-user-config.sh.
type LegacyUserConfig struct {
	// Variables are NAME=value entries in the order of the file; a later
	// entry of a name wins.
	Variables []string
	// Notes are the lines that were not read: an assignment with an
	// expansion, which is skipped, and a statement that is not an
	// assignment, after which nothing is read, as it could change which
	// assignments run.
	Notes []ImportNote
}

// ReadLegacyUserConfig reads the literal assignments of the
// taito-user-config.sh at path without running it, the way
// 'taito-go config import' reads a taito-config.sh. A missing file reads as
// none.
func ReadLegacyUserConfig(path string) (LegacyUserConfig, error) {
	data, err := os.ReadFile(path)

	switch {
	case errors.Is(err, os.ErrNotExist):
		return LegacyUserConfig{}, nil
	case err != nil:
		return LegacyUserConfig{}, fmt.Errorf("read %s: %w", LegacyUserConfigName, err)
	}

	var config LegacyUserConfig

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
			config.Notes = append(
				config.Notes,
				ImportNote{
					Line:    line,
					Problem: "not an assignment; the lines from here on are not read",
				},
			)

			break
		}

		name := statement[match[2]:match[3]]
		value, next, expanded := legacyLiteral(input[match[1]:])

		if next < 0 {
			config.Notes = append(
				config.Notes,
				ImportNote{
					Line:    line,
					Name:    name,
					Problem: "not a literal value; the lines from here on are not read",
				},
			)

			break
		}

		next += match[1]
		line += strings.Count(input[:next], "\n")
		input = input[next:]

		if expanded {
			config.Notes = append(
				config.Notes,
				ImportNote{Line: start, Name: name, Problem: "expands a variable; skipped"},
			)

			continue
		}

		config.Variables = append(config.Variables, name+"="+value)
	}

	return config, nil
}
