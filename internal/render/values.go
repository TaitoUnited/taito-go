package render

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Values reads the YAML files of sources in order and merges them:
// mappings merge key by key, and other values replace earlier ones. In
// their scalars, keys included, ${NAME} stands for what lookup returns for
// NAME, and $${ for a literal ${; a NAME that lookup does not know is an
// error that names the file. An unquoted scalar is typed after the
// replacement, as in replicas: ${replicas}. A source that does not exist
// is skipped, but one of them must exist. It returns the merged values
// and the sources that it read.
func Values(
	lookup func(string) (string, bool),
	sources ...string,
) (map[string]any, []string, error) {
	merged := map[string]any{}

	var read []string

	for _, source := range sources {
		data, err := os.ReadFile(source)

		if errors.Is(err, os.ErrNotExist) {
			continue
		}

		if err != nil {
			return nil, nil, fmt.Errorf("read values file: %w", err)
		}

		values, err := expandDocument(source, data, lookup)

		if err != nil {
			return nil, nil, err
		}

		merge(merged, values)

		read = append(read, source)
	}

	if len(read) == 0 {
		return nil, nil, fmt.Errorf(
			"none of the values files exists: %s",
			strings.Join(sources, ", "),
		)
	}

	return merged, read, nil
}

// expandDocument parses the YAML document of source and replaces the
// references in its scalars.
func expandDocument(
	source string,
	data []byte,
	lookup func(string) (string, bool),
) (map[string]any, error) {
	decoder := yaml.NewDecoder(bytes.NewReader(data))

	var root yaml.Node

	if err := decoder.Decode(&root); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("read %s: %w", source, err)
	}

	var extra yaml.Node

	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("read %s: expected a single YAML document", source)
	}

	var unknown []string

	expandScalars(&root, func(value string) string {
		expanded, missing := ExpandBraced(value, lookup)

		for _, name := range missing {
			if !slices.Contains(unknown, name) {
				unknown = append(unknown, name)
			}
		}

		return expanded
	})

	if len(unknown) > 0 {
		slices.Sort(unknown)

		return nil, fmt.Errorf(
			"%s refers to %s, which is neither under variables in taito.yaml nor a TAITO_* value; "+
				"define it under variables, or write $${ for a literal ${",
			source,
			strings.Join(unknown, ", "),
		)
	}

	var document map[string]any

	if err := root.Decode(&document); err != nil && root.Kind != 0 {
		return nil, fmt.Errorf("read %s: expected a YAML mapping: %w", source, err)
	}

	normalizeMapping(document)

	return document, nil
}

// ExpandBraced replaces the ${NAME} references of input with what lookup
// returns, and $${ with a literal ${. Everything else stays as it is: a
// bare $NAME, and a ${...} whose content is not a variable name, such as
// ${path.root}. It returns the names that lookup does not know, whose
// references are left out.
func ExpandBraced(input string, lookup func(string) (string, bool)) (string, []string) {
	if !strings.Contains(input, "${") {
		return input, nil
	}

	var (
		output  strings.Builder
		missing []string
	)

	for index := 0; index < len(input); {
		rest := input[index:]

		switch {
		case strings.HasPrefix(rest, "$${"):
			output.WriteString("${")

			index += 3
		case strings.HasPrefix(rest, "${"):
			end := 2

			for end < len(rest) && variableByte(rest[end], end == 2) {
				end++
			}

			if end == 2 || end == len(rest) || rest[end] != '}' {
				output.WriteString("${")

				index += 2

				continue
			}

			name := rest[2:end]
			value, found := lookup(name)

			if !found && !slices.Contains(missing, name) {
				missing = append(missing, name)
			}

			output.WriteString(value)

			index += end + 1
		default:
			output.WriteByte(input[index])

			index++
		}
	}

	return output.String(), missing
}

// JSON encodes values as indented JSON, as Terraform reads a .tfvars.json
// file.
func JSON(values map[string]any) ([]byte, error) {
	var out bytes.Buffer

	encoding := json.NewEncoder(&out)
	encoding.SetIndent("", "  ")
	encoding.SetEscapeHTML(false)

	if err := encoding.Encode(values); err != nil {
		return nil, fmt.Errorf("encode values as JSON: %w", err)
	}

	return out.Bytes(), nil
}

// YAML encodes values as YAML, as Helm reads a values file.
func YAML(values map[string]any) ([]byte, error) {
	var out bytes.Buffer

	encoding := yaml.NewEncoder(&out)
	encoding.SetIndent(2)

	if err := encoding.Encode(values); err != nil {
		return nil, fmt.Errorf("encode values as YAML: %w", err)
	}

	if err := encoding.Close(); err != nil {
		return nil, fmt.Errorf("encode values as YAML: %w", err)
	}

	return out.Bytes(), nil
}
