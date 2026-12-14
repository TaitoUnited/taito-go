package render

import (
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/fsutil"
)

// Expand replaces shell-style variable references. When escapeDollar is set,
// a pair of dollar signs is written literally as one dollar sign.
func Expand(input string, lookup func(string) string, escapeDollar bool) string {
	var output strings.Builder

	output.Grow(len(input))

	for i := 0; i < len(input); {
		if input[i] != '$' || i+1 == len(input) {
			output.WriteByte(input[i])
			i++

			continue
		}

		if escapeDollar && input[i+1] == '$' {
			output.WriteByte('$')

			i += 2

			continue
		}

		start := i + 1
		braced := input[start] == '{'

		if braced {
			start++
		}

		end := start

		for end < len(input) && variableByte(input[end], end == start) {
			end++
		}

		if end == start || braced && (end == len(input) || input[end] != '}') {
			output.WriteByte('$')

			i++

			continue
		}

		output.WriteString(lookup(input[start:end]))
		i = end

		if braced {
			i++
		}
	}

	return output.String()
}

func variableByte(ch byte, first bool) bool {
	return ch == '_' || ch >= 'A' && ch <= 'Z' || ch >= 'a' && ch <= 'z' ||
		!first && ch >= '0' && ch <= '9'
}

type TemplateOptions struct {
	EscapeDollar bool
	// Strict fails when the template refers to an unset variable instead of
	// writing an empty value.
	Strict       bool
	ReplaceFirst string
	Replacement  string
	// Lookup reads the variables. It defaults to os.LookupEnv.
	Lookup func(string) (string, bool)
}

func Template(source, destination string, options TemplateOptions) error {
	data, err := os.ReadFile(source)

	if err != nil {
		return fmt.Errorf("read template: %w", err)
	}

	output, missing := expandEnvironment(string(data), options.Lookup, options.EscapeDollar)

	if options.Strict && len(missing) > 0 {
		return fmt.Errorf("%s refers to unset variables: %s", source, strings.Join(missing, ", "))
	}

	if options.ReplaceFirst != "" {
		lines := strings.SplitAfter(output, "\n")

		for index, line := range lines {
			lines[index] = strings.Replace(line, options.ReplaceFirst, options.Replacement, 1)
		}

		output = strings.Join(lines, "")
	}

	return write(destination, func(out io.Writer) error {
		_, err := io.WriteString(out, output)
		return err
	})
}

// write writes a rendered file. Rendered files can hold secrets from the
// environment, so only the user can read them.
func write(destination string, render func(io.Writer) error) error {
	return fsutil.WriteAtomic(destination, 0o600, render)
}

// expandEnvironment expands input from lookup, or the process environment
// when lookup is nil, and returns the names of referenced variables that are
// not set.
func expandEnvironment(
	input string,
	lookup func(string) (string, bool),
	escapeDollar bool,
) (string, []string) {
	if lookup == nil {
		lookup = os.LookupEnv
	}

	var missing []string

	output := Expand(input, func(name string) string {
		value, found := lookup(name)

		if !found && !slices.Contains(missing, name) {
			missing = append(missing, name)
		}

		return value
	}, escapeDollar)

	return output, missing
}
