package project

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// merge deep-merges overlay onto base without changing either. Mappings
// merge key by key, an explicit null removes a key, and every other value
// (sequences and scalars included) replaces the base value.
func merge(base, overlay *yaml.Node) *yaml.Node {
	base, overlay = dereference(base), dereference(overlay)

	if base == nil || base.Kind != yaml.MappingNode || overlay.Kind != yaml.MappingNode {
		return overlay
	}

	merged := *base
	merged.Value = ""
	merged.Content = slices.Clone(base.Content)

	for index := 0; index+1 < len(overlay.Content); index += 2 {
		key, value := overlay.Content[index], overlay.Content[index+1]
		existing := keyIndex(&merged, key.Value)

		switch {
		case isNull(dereference(value)):
			if existing >= 0 {
				merged.Content = slices.Delete(merged.Content, existing, existing+2)
			}
		case existing >= 0:
			merged.Content[existing] = key
			merged.Content[existing+1] = merge(merged.Content[existing+1], value)
		default:
			merged.Content = append(merged.Content, key, value)
		}
	}

	return &merged
}

// expandMergeKeys writes the keys that a mapping takes from a YAML merge
// key, '<<: *anchor', into the mapping itself, in node and everything
// under it. The configuration is merged and checked key by key, where a
// merge key would be one more key: an environment that takes the settings
// of another with '<<' would lose them to the base settings, which a
// decoder ranks above what a merge key brings. A key of the mapping itself
// wins, and of several merged mappings the first that has the key.
func expandMergeKeys(node *yaml.Node, seen map[*yaml.Node]bool) {
	if node == nil || seen[node] {
		return
	}

	seen[node] = true

	if node.Kind == yaml.AliasNode {
		expandMergeKeys(node.Alias, seen)
		return
	}

	for _, child := range node.Content {
		expandMergeKeys(child, seen)
	}

	if node.Kind != yaml.MappingNode {
		return
	}

	var own, merged []*yaml.Node

	for index := 0; index+1 < len(node.Content); index += 2 {
		key, value := node.Content[index], node.Content[index+1]

		if key.Tag != "!!merge" {
			own = append(own, key, value)
			continue
		}

		sources := []*yaml.Node{value}

		if value.Kind == yaml.SequenceNode {
			sources = value.Content
		}

		for _, source := range sources {
			if source = dereference(source); source.Kind == yaml.MappingNode {
				merged = append(merged, source.Content...)
			}
		}
	}

	if len(own) == len(node.Content) {
		return
	}

	content := &yaml.Node{Kind: yaml.MappingNode, Content: own}

	for index := 0; index+1 < len(merged); index += 2 {
		if keyIndex(content, merged[index].Value) < 0 {
			content.Content = append(content.Content, merged[index], merged[index+1])
		}
	}

	node.Content = content.Content
}

// shorthandSecret marks the mapping that expandSecretTypes wrote in place
// of a secret given as its type alone. A mapping node has no value of its
// own, so the encoder never writes the mark.
const shorthandSecret = "secret given as its type"

// expandSecretTypes writes a secret that is given as its type alone, such
// as `api-key: manual`, as the mapping that it stands for, in the secrets
// of root and of its environments. The configuration merges and checks
// mappings, so an environment may then add a store to such a secret. The
// type alone says all of how the value is made: the mapping sets length,
// domain and subject to null, so that the length of an entry under it,
// such as the base entry of an environment, does not stay with another
// type. collapseSecretTypes undoes it for config print.
func expandSecretTypes(root *yaml.Node) error {
	sections := []*yaml.Node{root}

	if environments := child(root, "environments"); environments != nil {
		for index := 1; index < len(environments.Content); index += 2 {
			sections = append(sections, environments.Content[index])
		}
	}

	var problems []error

	for _, section := range sections {
		secrets := child(section, "secrets")

		if secrets == nil || secrets.Kind != yaml.MappingNode {
			continue
		}

		for index := 1; index < len(secrets.Content); index += 2 {
			value := dereference(secrets.Content[index])

			switch {
			case isNull(value):
			case value.Kind == yaml.SequenceNode,
				value.Kind == yaml.ScalarNode && strings.TrimSpace(value.Value) == "":
				problems = append(problems, positioned(value, fmt.Errorf(
					"secrets entry %q must be a type, such as manual, or a mapping of settings; "+
						"write {} for a secret without settings",
					secrets.Content[index-1].Value,
				)))
			case value.Kind == yaml.ScalarNode:
				secrets.Content[index] = shorthandMapping(value)
			case value.Kind == yaml.MappingNode:
				if at := keyIndex(value, "generate"); at >= 0 {
					problems = append(problems, positioned(
						value.Content[at],
						errors.New(
							"a secret has no generate: set type and length on the secret itself, "+
								"such as `type: manual`, or write the secret as its type alone",
						),
					))
				}
			}
		}
	}

	return errors.Join(problems...)
}

// shorthandMapping returns the mapping that a secret given as the type
// kind stands for, at the position of kind.
func shorthandMapping(kind *yaml.Node) *yaml.Node {
	scalar := func(value, tag string) *yaml.Node {
		return &yaml.Node{
			Kind: yaml.ScalarNode, Tag: tag, Value: value, Line: kind.Line, Column: kind.Column,
		}
	}

	content := []*yaml.Node{scalar("type", "!!str"), kind}

	for _, name := range []string{"length", "domain", "subject"} {
		content = append(content, scalar(name, "!!str"), scalar("null", "!!null"))
	}

	return &yaml.Node{
		Kind:    yaml.MappingNode,
		Tag:     "!!map",
		Value:   shorthandSecret,
		Line:    kind.Line,
		Column:  kind.Column,
		Content: content,
	}
}

// collapseSecretTypes returns node with every secret that
// expandSecretTypes expanded as it was written, without changing node.
func collapseSecretTypes(node *yaml.Node) *yaml.Node {
	if node == nil || node.Kind == yaml.AliasNode || len(node.Content) == 0 {
		return node
	}

	if node.Kind == yaml.MappingNode && node.Value == shorthandSecret {
		return node.Content[1]
	}

	collapsed := *node
	collapsed.Content = make([]*yaml.Node, len(node.Content))

	for index, item := range node.Content {
		collapsed.Content[index] = collapseSecretTypes(item)
	}

	return &collapsed
}

// child returns the value of name in a mapping, or nil when node is no
// mapping or has no such key.
func child(node *yaml.Node, name string) *yaml.Node {
	node = dereference(node)

	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}

	if index := keyIndex(node, name); index >= 0 {
		return dereference(node.Content[index+1])
	}

	return nil
}

func keyIndex(mapping *yaml.Node, name string) int {
	for index := 0; index+1 < len(mapping.Content); index += 2 {
		if mapping.Content[index].Value == name {
			return index
		}
	}

	return -1
}

func dereference(node *yaml.Node) *yaml.Node {
	for node != nil && node.Kind == yaml.AliasNode {
		node = node.Alias
	}

	return node
}

func isNull(node *yaml.Node) bool {
	return node != nil && node.Kind == yaml.ScalarNode && node.ShortTag() == "!!null"
}

// walk follows path through mappings. It returns the key node of the deepest
// segment found and whether the whole path was found.
func walk(node *yaml.Node, path []string) (*yaml.Node, bool) {
	var key *yaml.Node

	for _, segment := range path {
		node = dereference(node)

		if node == nil || node.Kind != yaml.MappingNode {
			return key, false
		}

		index := keyIndex(node, segment)

		if index < 0 {
			return key, false
		}

		key, node = node.Content[index], node.Content[index+1]
	}

	return key, true
}

// checkFields reports keys that the target type does not accept and keys
// that repeat in a mapping. yaml.Node.Decode has no strict mode of its own.
func checkFields(node *yaml.Node, target reflect.Type) []error {
	node = dereference(node)

	for target.Kind() == reflect.Pointer {
		target = target.Elem()
	}

	var problems []error

	switch node.Kind {
	case yaml.MappingNode:
		var fields map[string]reflect.Type

		if target.Kind() == reflect.Struct {
			fields = yamlFields(target)
		}

		seen := make(map[string]*yaml.Node)

		for index := 0; index+1 < len(node.Content); index += 2 {
			key, value := node.Content[index], node.Content[index+1]

			if key.Value == "<<" {
				continue
			}

			// Decoding into a yaml.Node keeps repeated keys, and merge and walk
			// only see the first of them, so a repeat would silently lose
			// settings. Report it with its position like any other problem.
			if previous, found := seen[key.Value]; found {
				problems = append(
					problems,
					positioned(
						key,
						fmt.Errorf(
							"mapping key %q already defined at line %d",
							key.Value,
							previous.Line,
						),
					),
				)

				continue
			}

			seen[key.Value] = key

			switch target.Kind() {
			case reflect.Struct:
				field, found := fields[key.Value]

				if !found {
					problems = append(
						problems,
						positioned(key, fmt.Errorf("field %s is not allowed here", key.Value)),
					)

					continue
				}

				problems = append(problems, checkFields(value, field)...)
			case reflect.Map:
				problems = append(problems, checkFields(value, target.Elem())...)
			}
		}
	case yaml.SequenceNode:
		if target.Kind() == reflect.Slice {
			for _, item := range node.Content {
				problems = append(problems, checkFields(item, target.Elem())...)
			}
		}
	}

	return problems
}

func yamlFields(target reflect.Type) map[string]reflect.Type {
	fields := make(map[string]reflect.Type)

	for index := range target.NumField() {
		field := target.Field(index)

		if !field.IsExported() {
			continue
		}

		name, options, _ := strings.Cut(field.Tag.Get("yaml"), ",")

		switch {
		case name == "-":
		case strings.Contains(options, "inline"):
			for inlineName, inlineType := range yamlFields(field.Type) {
				fields[inlineName] = inlineType
			}
		case name == "":
			fields[strings.ToLower(field.Name)] = field.Type
		default:
			fields[name] = field.Type
		}
	}

	return fields
}

// fieldError locates a validation problem by its path in the configuration.
type fieldError struct {
	path []string
	err  error
}

func (e *fieldError) Error() string { return e.err.Error() }
func (e *fieldError) Unwrap() error { return e.err }

// entry attaches a configuration path to err, or returns nil.
func entry(err error, path ...string) error {
	if err == nil {
		return nil
	}

	return &fieldError{path: path, err: err}
}

// positionError locates a problem at a node of the configuration.
type positionError struct {
	line, column int
	// node is the node of the problem, which tells the file that it is
	// in when the configuration merges several.
	node *yaml.Node
	err  error
}

func (e *positionError) Error() string { return e.err.Error() }
func (e *positionError) Unwrap() error { return e.err }

func positioned(node *yaml.Node, err error) error {
	return &positionError{line: node.Line, column: node.Column, node: node, err: err}
}

// source is a YAML file that problems are reported against.
type source struct {
	path string
	// root locates problems that name a configuration path; it may be nil.
	root *yaml.Node
	// origins are the nodes that come from other files than path, such as
	// a defaults file, by node, with the path of their file.
	origins map[*yaml.Node]string
	// parts are the nodes of the parts of the configuration, likewise.
	parts map[*yaml.Node]string
}

// file returns the file that node is in.
func (src source) file(node *yaml.Node) string {
	if origin, found := src.origins[node]; found {
		return origin
	}

	if part, found := src.parts[node]; found {
		return part
	}

	return src.path
}

// report prefixes each problem in err with the file name and, where known,
// the line and column it refers to.
func (src source) report(err error) error {
	if err == nil {
		return nil
	}

	var problems []error

	for _, problem := range flatten(err) {
		location := src.path

		var atNode *positionError
		var atPath *fieldError

		switch {
		case errors.As(problem, &atNode):
			location = fmt.Sprintf("%s:%d:%d", src.file(atNode.node), atNode.line, atNode.column)
		case errors.As(problem, &atPath):
			if key, _ := walk(src.root, atPath.path); key != nil {
				location = fmt.Sprintf("%s:%d:%d", src.file(key), key.Line, key.Column)
			}
		}

		problems = append(problems, fmt.Errorf("%s: %w", location, problem))
	}

	return errors.Join(problems...)
}

// report locates the problems in err in the configuration file, naming the
// environment they were found in, if any. node is the configuration that
// was checked.
func (file File) report(environment string, node *yaml.Node, err error) error {
	if err == nil || environment == "" {
		return source{file.Path, node, file.origins, file.partNodes}.report(err)
	}

	problems := flatten(err)
	label := fmt.Sprintf("environment %q", environment)

	if pattern := file.PatternOf(environment); pattern != "" {
		label += fmt.Sprintf(" (pattern %q)", pattern)
	}

	for index, problem := range problems {
		problems[index] = fmt.Errorf("%s: %w", label, problem)
	}

	return source{file.Path, node, file.origins, file.partNodes}.report(errors.Join(problems...))
}

func flatten(err error) []error {
	joined, ok := err.(interface{ Unwrap() []error })

	if !ok {
		return []error{err}
	}

	var leaves []error

	for _, inner := range joined.Unwrap() {
		leaves = append(leaves, flatten(inner)...)
	}

	return leaves
}
