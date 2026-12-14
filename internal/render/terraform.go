package render

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"os"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// TerraformVariables merges YAML variable files into a JSON file for
// Terraform, expanding the variables that lookup reads, or the process
// environment when lookup is nil. Warnings about unset variables go to
// warnings.
func TerraformVariables(
	warnings io.Writer,
	lookup func(string) (string, bool),
	destination string,
	sources ...string,
) error {
	merged := make(map[string]any)

	for _, source := range sources {
		values, err := variables(warnings, lookup, source)

		if err != nil {
			return err
		}

		merge(merged, values)
	}

	return write(destination, func(out io.Writer) error {
		encoding := json.NewEncoder(out)
		encoding.SetIndent("", "  ")

		if err := encoding.Encode(merged); err != nil {
			return fmt.Errorf("encode Terraform variables for %s: %w", destination, err)
		}

		return nil
	})
}

func variables(
	warnings io.Writer,
	lookup func(string) (string, bool),
	source string,
) (map[string]any, error) {
	data, err := os.ReadFile(source)

	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("read Terraform variables: %w", err)
	}

	decoder := yaml.NewDecoder(bytes.NewReader(data))

	var root yaml.Node

	if err := decoder.Decode(&root); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("read Terraform variables in %s: %w", source, err)
	}

	var extra yaml.Node

	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf(
			"read Terraform variables in %s: expected a single YAML document",
			source,
		)
	}

	var missing []string

	expandScalars(&root, func(value string) string {
		expanded, unset := expandEnvironment(value, lookup, false)

		for _, name := range unset {
			if !slices.Contains(missing, name) {
				missing = append(missing, name)
			}
		}

		return expanded
	})

	if len(missing) > 0 && warnings != nil {
		fmt.Fprintf(
			warnings,
			"Warning: %s refers to unset variables, which become empty: %s\n",
			source,
			strings.Join(missing, ", "),
		)
	}

	var document map[string]any

	if err := root.Decode(&document); err != nil && root.Kind != 0 {
		return nil, fmt.Errorf(
			"read Terraform variables in %s: expected a YAML mapping: %w",
			source,
			err,
		)
	}

	normalizeMapping(document)

	return document, nil
}

// expandScalars expands the variables in the scalars of node, keys
// included, after parsing, so that values cannot change the structure of
// the document: a value such as "Shop #2" or "a: b" stays a string. An
// unquoted scalar is typed after expansion as if it had been written so,
// as in count: ${replicas}, and one that expands to a flow sequence or
// mapping, as in zones: ${zones} with "[a, b]", becomes one.
func expandScalars(node *yaml.Node, expand func(string) string) {
	for _, child := range node.Content {
		expandScalars(child, expand)
	}

	if node.Kind != yaml.ScalarNode {
		return
	}

	value := expand(node.Value)

	if value == node.Value {
		return
	}

	node.Value = value

	if node.Style != 0 || node.Tag != "" && node.Tag != "!!str" && node.Tag != "!!null" {
		return
	}

	node.Tag = ""

	if strings.HasPrefix(value, "[") || strings.HasPrefix(value, "{") {
		var flow yaml.Node

		if yaml.Unmarshal([]byte(value), &flow) == nil && len(flow.Content) == 1 {
			*node = *flow.Content[0]
		}
	}
}

func normalizeMapping(mapping map[string]any) {
	for key, value := range mapping {
		mapping[key] = normalizeValue(value)
	}
}

func normalizeValue(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		normalizeMapping(typed)
	case map[any]any:
		mapping := make(map[string]any, len(typed))

		for key, value := range typed {
			mapping[fmt.Sprint(key)] = normalizeValue(value)
		}

		return mapping
	case []any:
		for index, item := range typed {
			typed[index] = normalizeValue(item)
		}
	case time.Time:
		return typed.UTC().Format("2006-01-02T15:04:05.000Z")
	case float64:
		if math.IsInf(typed, 0) || math.IsNaN(typed) {
			return nil
		}
	}

	return value
}

func merge(destination, overlay map[string]any) {
	for key, value := range overlay {
		base, baseIsMap := destination[key].(map[string]any)
		override, overrideIsMap := value.(map[string]any)

		if baseIsMap && overrideIsMap {
			merged := maps.Clone(base)
			merge(merged, override)
			destination[key] = merged
		} else {
			destination[key] = value
		}
	}
}
