package project

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/TaitoUnited/taito-go/internal/extension"
)

// environmentKey is a key of the environments section: an environment
// name, or a pattern, a prefix that ends in `-`, `.` or `_` and a trailing
// `*`, such as `pr-*`. The separator keeps a pattern from matching names
// that only start alike, such as database for d*, which the short
// commands would take for an environment.
var environmentKey = regexp.MustCompile(
	`^[a-zA-Z0-9][a-zA-Z0-9._-]*$|^[a-zA-Z0-9][a-zA-Z0-9._-]*[-._]\*$`,
)

// IsEnvironmentPattern reports whether key is a pattern of the
// environments section, such as `pr-*`.
func IsEnvironmentPattern(key string) bool {
	return strings.HasSuffix(key, "*") && environmentKey.MatchString(key)
}

// SampleEnvironment is the name that `taito-go config validate` resolves a
// pattern with: the pattern with `1` in place of its `*`, such as pr-1.
func SampleEnvironment(pattern string) string {
	return strings.TrimSuffix(pattern, "*") + "1"
}

// The variables of string values. ${env.name} and ${env.suffix} name the
// environment being resolved, ${project.name} the project; the forms that
// start with `$${env.` or `$${project.` stay literal, without one `$`.
const (
	variablePrefix        = "${env."
	escapedVariable       = "$${env."
	projectVariablePrefix = "${project."
	escapedProjectPrefix  = "$${project."
	// NameVariable is the name of the environment, such as pr-123.
	NameVariable = "${env.name}"
	// SuffixVariable is the part of the name that the `*` of a pattern
	// matched, such as 123 for pr-123 and pr-*.
	SuffixVariable = "${env.suffix}"
	// ProjectVariable is the name of the project: the name setting of
	// taito.yaml.
	ProjectVariable = "${project.name}"
)

// environmentName is what the variables of an environment's settings
// stand for.
type environmentName struct {
	name string
	// pattern is the pattern that matched name, if any, and suffix the
	// part of name that its `*` matched. Only the settings of the pattern
	// itself have ${env.suffix}.
	pattern, suffix string
	// project is the name of the project, empty when taito.yaml sets none.
	project string
}

// HasVariable reports whether value holds a variable, escaped or not.
func HasVariable(value string) bool {
	return strings.Contains(value, variablePrefix) || strings.Contains(value, projectVariablePrefix)
}

// expand replaces the variables of value.
func (vars environmentName) expand(value string) (string, error) {
	if !HasVariable(value) {
		return value, nil
	}

	var expanded strings.Builder

	for index := 0; index < len(value); {
		rest := value[index:]

		switch {
		case strings.HasPrefix(rest, escapedVariable):
			expanded.WriteString(variablePrefix)

			index += len(escapedVariable)
		case strings.HasPrefix(rest, escapedProjectPrefix):
			expanded.WriteString(projectVariablePrefix)

			index += len(escapedProjectPrefix)
		case strings.HasPrefix(rest, variablePrefix),
			strings.HasPrefix(rest, projectVariablePrefix):
			prefix := rest[:strings.IndexByte(rest, '.')+1]
			end := strings.IndexByte(rest, '}')

			if end < 0 {
				return "", fmt.Errorf(
					"%q has %s without a closing }; write $%s for a literal %s",
					value,
					prefix,
					prefix,
					prefix,
				)
			}

			if err := vars.write(&expanded, rest[:end+1], prefix, value); err != nil {
				return "", err
			}

			index += end + 1
		default:
			expanded.WriteByte(value[index])

			index++
		}
	}

	return expanded.String(), nil
}

// write writes what variable, found in value, stands for. prefix is the
// start of the variable, such as ${env.
func (vars environmentName) write(expanded *strings.Builder, variable, prefix, value string) error {
	switch variable {
	case NameVariable:
		expanded.WriteString(vars.name)
	case SuffixVariable:
		if vars.pattern == "" {
			return fmt.Errorf(
				"%s is only set in the settings of an environment pattern, such as pr-*; use %s here",
				SuffixVariable,
				NameVariable,
			)
		}

		expanded.WriteString(vars.suffix)
	case ProjectVariable:
		if vars.project == "" {
			return fmt.Errorf(
				"%s needs the name of the project: set name in %s, such as name: my-project",
				ProjectVariable,
				ConfigName,
			)
		}

		expanded.WriteString(vars.project)
	default:
		return fmt.Errorf(
			"unknown variable %s in %q: use %s, %s or %s, or $%s for a literal %s",
			variable,
			value,
			NameVariable,
			SuffixVariable,
			ProjectVariable,
			prefix,
			prefix,
		)
	}

	return nil
}

// substitute returns a copy of node with the variables of its string
// values replaced. Keys stay as they are.
func (vars environmentName) substitute(node *yaml.Node) (*yaml.Node, []error) {
	node = dereference(node)

	if node == nil {
		return nil, nil
	}

	copied := *node

	switch node.Kind {
	case yaml.ScalarNode:
		if node.ShortTag() != "!!str" {
			return &copied, nil
		}

		value, err := vars.expand(node.Value)

		if err != nil {
			return &copied, []error{positioned(node, err)}
		}

		copied.Value = value

		return &copied, nil
	case yaml.MappingNode, yaml.SequenceNode, yaml.DocumentNode:
		var problems []error

		copied.Content = make([]*yaml.Node, len(node.Content))

		for index, child := range node.Content {
			if node.Kind == yaml.MappingNode && index%2 == 0 {
				copied.Content[index] = child
				continue
			}

			value, errs := vars.substitute(child)
			copied.Content[index] = value

			problems = append(problems, errs...)
		}

		return &copied, problems
	default:
		return &copied, nil
	}
}

// EscapeVariables escapes value so that it stays literal in taito.yaml,
// where ${env.NAME} and ${project.NAME} are variables.
func EscapeVariables(value string) string {
	return strings.ReplaceAll(
		strings.ReplaceAll(value, variablePrefix, escapedVariable),
		projectVariablePrefix,
		escapedProjectPrefix,
	)
}

// longSampleLength is the length of the long sample name of a pattern,
// such as a pull request number or a branch name in a real name.
const longSampleLength = 30

// LongSampleEnvironment is a long name that pattern matches: its prefix
// and digits, 30 characters in all, such as pr-999999999999999999999999999.
func LongSampleEnvironment(pattern string) string {
	prefix := strings.TrimSuffix(pattern, "*")
	return prefix + strings.Repeat("9", max(1, longSampleLength-len(prefix)))
}

// LongNameProblems resolves each pattern with LongSampleEnvironment and
// reports the problems of a pattern that resolves with its short sample
// name, such as pr-1, but not with the long one: a limit such as the 53
// characters of a Helm release name that a long real name would break.
func (file File) LongNameProblems() []string {
	var problems []string

	for _, pattern := range file.Patterns() {
		if _, err := file.Resolve(SampleEnvironment(pattern)); err != nil {
			continue
		}

		name := LongSampleEnvironment(pattern)

		if _, err := file.Resolve(name); err != nil {
			problems = append(
				problems,
				fmt.Sprintf(
					"with a %d-character name such as %s, pattern %s breaks a limit: %v",
					len(name),
					name,
					pattern,
					err,
				),
			)
		}
	}

	return problems
}

// Patterns lists the environment patterns of the configuration, such as
// pr-*, sorted.
func (file File) Patterns() []string {
	return slices.Sorted(func(yield func(string) bool) {
		for key := range file.environments {
			if IsEnvironmentPattern(key) && !yield(key) {
				return
			}
		}
	})
}

// Sample is an environment that stands for an entry of the environments
// section: a named environment, or for a pattern a name that it matches,
// such as pr-1 for pr-*.
type Sample struct {
	// Name is the environment to resolve, and Entry the key of the
	// environments section that it stands for: Name itself, or the
	// pattern.
	Name, Entry string
}

// sampleAttempts is how many names Samples tries for a pattern.
const sampleAttempts = 1000

// Samples lists the environments that taito.yaml defines by name, sorted,
// then a sample name for each pattern, such as pr-1 for pr-*, so that
// what enumerates the environments of a project covers the pattern
// environments too. A sample is never avoid: pr-2 stands for pr-* when
// avoid is pr-1, the environment being compared with the others.
func (file File) Samples(avoid string) []Sample {
	var samples []Sample

	for _, name := range file.Environments() {
		samples = append(samples, Sample{Name: name, Entry: name})
	}

	for _, pattern := range file.Patterns() {
		prefix := strings.TrimSuffix(pattern, "*")

		// The first name that the pattern itself resolves: an environment
		// defined by name, such as pr-1, does not stand for the pattern.
		for suffix := 1; suffix <= sampleAttempts; suffix++ {
			name := prefix + strconv.Itoa(suffix)

			if name != avoid && file.PatternOf(name) == pattern {
				samples = append(samples, Sample{Name: name, Entry: pattern})
				break
			}
		}
	}

	return samples
}

// keys lists the entries of the environments section, names and
// patterns, sorted.
func (file File) keys() []string {
	return slices.Sorted(maps.Keys(file.environments))
}

// match returns the entry of the environments section for name: the
// environment of that name, or else the pattern that matches it.
func (file File) match(name string) (string, bool) {
	if _, found := file.environments[name]; found && !IsEnvironmentPattern(name) {
		return name, true
	}

	if !ValidName(name) {
		return "", false
	}

	// What the * matches, ${env.suffix}, starts with a letter or digit like
	// a name, so that it is never "..", ".", or an option such as -x where
	// a setting starts with it. The plugin conditions match by the same
	// rule.
	for _, pattern := range file.Patterns() {
		if extension.EnvironmentMatches(pattern, name) {
			return pattern, true
		}
	}

	return "", false
}

// Defines reports whether name is local, an environment of taito.yaml,
// or a name that one of its patterns matches.
func (file File) Defines(name string) bool {
	_, found := file.match(name)
	return found || name == LocalEnvironment
}

// PatternOf returns the pattern that the environment name resolves to,
// such as pr-* for pr-123, or an empty string for a named environment.
func (file File) PatternOf(name string) string {
	if key, found := file.match(name); found && IsEnvironmentPattern(key) {
		return key
	}

	return ""
}

// chain lists the entries that make up the overrides of key: the
// environments that it extends, the farthest first, and key itself.
func (file File) chain(key string) []string {
	var keys []string

	for key != "" {
		keys = append([]string{key}, keys...)
		key = file.extends[key]
	}

	return keys
}

// variables returns what the variables of the settings of key stand for
// when environment name is resolved through it.
func (file File) variables(name, key string) environmentName {
	vars := file.vars(name)

	if IsEnvironmentPattern(key) {
		vars.pattern, vars.suffix = key, strings.TrimPrefix(name, strings.TrimSuffix(key, "*"))
	}

	return vars
}

// vars returns what the variables of the base settings stand for when
// environment name is resolved.
func (file File) vars(name string) environmentName {
	return environmentName{name: name, project: file.name}
}

// checkEnvironments checks what relates the entries of the environments
// section: the environments that they extend and the patterns that match
// the same names.
func (file File) checkEnvironments(keys map[string]*yaml.Node) []error {
	var problems []error

	for _, key := range slices.Sorted(maps.Keys(file.extends)) {
		target := file.extends[key]
		_, defined := file.environments[target]

		switch {
		case IsEnvironmentPattern(target):
			problems = append(
				problems,
				positioned(
					keys[key],
					fmt.Errorf(
						"environment %q extends %q, a pattern; extend an environment by its name",
						key,
						target,
					),
				),
			)
		case !defined:
			problems = append(
				problems,
				positioned(
					keys[key],
					fmt.Errorf("environment %q extends %q, which is not defined%s", key, target,
						suggestion(target, file.Environments())),
				),
			)
		}
	}

	for _, key := range slices.Sorted(maps.Keys(file.extends)) {
		seen := map[string]bool{key: true}

		for next := file.extends[key]; next != ""; next = file.extends[next] {
			if seen[next] {
				problems = append(
					problems,
					positioned(
						keys[key],
						fmt.Errorf(
							"environment %q extends itself through %q; remove one of the extends",
							key,
							next,
						),
					),
				)

				break
			}

			seen[next] = true
		}
	}

	patterns := file.Patterns()

	for index, pattern := range patterns {
		for _, other := range patterns[index+1:] {
			first, second := strings.TrimSuffix(pattern, "*"), strings.TrimSuffix(other, "*")

			if strings.HasPrefix(first, second) || strings.HasPrefix(second, first) {
				problems = append(
					problems,
					positioned(
						keys[other],
						fmt.Errorf("patterns %q and %q both match names such as %q; "+
							"give each pattern a prefix that does not start with the other", pattern, other, SampleEnvironment(max(pattern, other))),
					),
				)
			}
		}
	}

	return problems
}
