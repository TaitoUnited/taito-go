package compose

import (
	"fmt"
	"regexp"
	"slices"

	"go.yaml.in/yaml/v3"
)

// interpolation matches what Docker Compose interpolates in a value: an
// escaped dollar sign, a braced reference with an optional operator, or
// a bare reference.
var interpolation = regexp.MustCompile(
	`\$\$|\$\{([a-zA-Z_][a-zA-Z0-9_]*)(:?[-?+])?|\$([a-zA-Z_][a-zA-Z0-9_]*)`,
)

// RequiredVariables returns the sorted names of the variables that the
// Compose file in data reads without a default: $NAME, ${NAME} and
// ${NAME:?message}. Compose leaves the first two blank, with a warning,
// and fails on the third when the variable is not set. References with a
// default or a replacement, such as ${NAME:-value}, need no value, and
// comments are not read.
func RequiredVariables(data []byte) ([]string, error) {
	var document yaml.Node

	if err := yaml.Unmarshal(data, &document); err != nil {
		return nil, fmt.Errorf("read Compose file: %w", err)
	}

	var names []string

	var visit func(node *yaml.Node, key bool)

	visit = func(node *yaml.Node, key bool) {
		switch node.Kind {
		case yaml.AliasNode:
			// The anchor is visited where it is defined.
		case yaml.ScalarNode:
			// Compose interpolates values, not keys.
			if key {
				return
			}

			for _, match := range interpolation.FindAllStringSubmatch(node.Value, -1) {
				name := match[1] + match[3]

				if name == "" {
					continue
				}

				switch match[2] {
				case "", "?", ":?":
					names = append(names, name)
				}
			}
		default:
			for index, child := range node.Content {
				visit(child, node.Kind == yaml.MappingNode && index%2 == 0)
			}
		}
	}

	visit(&document, false)
	slices.Sort(names)

	return slices.Compact(names), nil
}
