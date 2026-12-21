package project

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// The variables of the variables section. ${var.NAME} stands for the value
// of NAME in the environment being resolved, in every string value of
// taito.yaml, the values of other variables included; $${var. stays
// literal, without one `$`.
const (
	valuePrefix        = "${var."
	escapedValuePrefix = "$${var."
	variablesKey       = "variables"
)

// TaitoPrefix starts the names of the values that Taito provides, such as
// TAITO_ENV. A project variable cannot start with it, in any case.
const TaitoPrefix = "TAITO_"

// variableReference is the name of a ${var.NAME} reference.
var variableReference = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

// toolVariablePrefixes start the names of the variables that the tools
// that get the project variables read themselves, and toolVariables are
// other such names. A project variable with one of them would change how
// the tool runs instead of giving a value to a project file.
var (
	toolVariablePrefixes = []string{"COMPOSE_", "DOCKER_", "TF_", "HELM_", "BUILDKIT_", "BUILDX_"}
	toolVariables        = []string{
		"PATH",
		"HOME",
		"USER",
		"SHELL",
		"PWD",
		"TMPDIR",
		"KUBECONFIG",
		"SSH_AUTH_SOCK",
	}
)

// VariableNameProblem tells why name cannot be a project variable, or
// returns "" for a name that can: a name of letters, digits and
// underscores that does not start with a digit, so that it is a valid
// environment variable and a valid Terraform variable, and that neither
// Taito nor the tools reserve.
func VariableNameProblem(name string) string {
	switch {
	case !variableReference.MatchString(name):
		return "use letters, digits and _, not starting with a digit"
	case strings.HasPrefix(strings.ToUpper(name), TaitoPrefix):
		return "names that start with " + TaitoPrefix + " or taito_ are reserved for the values that Taito provides"
	case slices.Contains(toolVariables, name):
		return "the tools that get the variables read " + name + " themselves"
	}

	for _, prefix := range toolVariablePrefixes {
		if strings.HasPrefix(name, prefix) {
			return "the tools that get the variables read the " + prefix + " variables themselves"
		}
	}

	return ""
}

// HasValueReference reports whether value holds a ${var.NAME} reference,
// escaped or not.
func HasValueReference(value string) bool { return strings.Contains(value, valuePrefix) }

// EscapeValueReferences escapes value so that ${var. stays literal in
// taito.yaml.
func EscapeValueReferences(value string) string {
	return strings.ReplaceAll(value, valuePrefix, escapedValuePrefix)
}

// variableSet holds the variables section of one environment while its
// references are resolved.
type variableSet struct {
	// nodes are the value nodes by name, and resolved the values whose
	// references are replaced.
	nodes    map[string]*yaml.Node
	resolved map[string]string
	// resolving are the variables whose values are being resolved, in
	// order, for the message about a cycle.
	resolving []string
}

// readVariables reads the variables section of node, a merged
// configuration, and resolves the references between the variables.
func readVariables(node *yaml.Node) (map[string]string, []error) {
	set := variableSet{nodes: map[string]*yaml.Node{}, resolved: map[string]string{}}
	node = dereference(node)

	if node == nil || node.Kind != yaml.MappingNode {
		return set.resolved, nil
	}

	index := keyIndex(node, variablesKey)

	if index < 0 {
		return set.resolved, nil
	}

	section := dereference(node.Content[index+1])

	if isNull(section) {
		return set.resolved, nil
	}

	if section.Kind != yaml.MappingNode {
		return set.resolved, []error{
			positioned(section, errors.New("variables must map variable names to values")),
		}
	}

	var problems []error

	for index := 0; index+1 < len(section.Content); index += 2 {
		key, value := section.Content[index], dereference(section.Content[index+1])

		switch problem := VariableNameProblem(key.Value); {
		case problem != "":
			problems = append(
				problems,
				positioned(key, fmt.Errorf("invalid variable name %q: %s", key.Value, problem)),
			)
		case isNull(value):
			// A null in the base settings sets nothing, as in an environment.
		case value.Kind != yaml.ScalarNode:
			problems = append(
				problems,
				positioned(
					value,
					fmt.Errorf(
						"variable %s must be a string, a number or a boolean; give a Terraform module "+
							"a list or a mapping in deployments.terraform.NAME.variables",
						key.Value,
					),
				),
			)
		case strings.ContainsRune(value.Value, 0):
			problems = append(
				problems,
				positioned(value, fmt.Errorf("variable %s contains a null byte", key.Value)),
			)
		default:
			set.nodes[key.Value] = value
		}
	}

	for _, name := range slices.Sorted(maps.Keys(set.nodes)) {
		if _, err := set.value(name); err != nil {
			problems = append(problems, positioned(set.nodes[name], err))
		}
	}

	return set.resolved, problems
}

// value returns the value of the variable name with its references
// replaced.
func (set *variableSet) value(name string) (string, error) {
	if value, done := set.resolved[name]; done {
		return value, nil
	}

	node, defined := set.nodes[name]

	if !defined {
		return "", fmt.Errorf(
			"unknown variable ${var.%s}: define %s under variables%s",
			name,
			name,
			suggestion(name, slices.Sorted(maps.Keys(set.nodes))),
		)
	}

	if slices.Contains(set.resolving, name) {
		return "", fmt.Errorf(
			"variable %s refers to itself through %s; remove one of the references",
			name,
			strings.Join(append(slices.Clone(set.resolving), name), " → "),
		)
	}

	// Only a string holds references: true and 5432 are written out as
	// they are.
	if node.ShortTag() != "!!str" {
		set.resolved[name] = node.Value
		return node.Value, nil
	}

	set.resolving = append(set.resolving, name)
	value, err := expandValues(node.Value, set.value)
	set.resolving = set.resolving[:len(set.resolving)-1]

	if err != nil {
		return "", err
	}

	set.resolved[name] = value

	return value, nil
}

// expandValues replaces the ${var.NAME} references of value with what
// lookup returns for NAME.
func expandValues(value string, lookup func(string) (string, error)) (string, error) {
	if !HasValueReference(value) {
		return value, nil
	}

	var expanded strings.Builder

	for index := 0; index < len(value); {
		rest := value[index:]

		switch {
		case strings.HasPrefix(rest, escapedValuePrefix):
			expanded.WriteString(valuePrefix)

			index += len(escapedValuePrefix)
		case strings.HasPrefix(rest, valuePrefix):
			end := strings.IndexByte(rest, '}')

			if end < 0 {
				return "", fmt.Errorf(
					"%q has %s without a closing }; write $%s for a literal %s",
					value,
					valuePrefix,
					valuePrefix,
					valuePrefix,
				)
			}

			name := rest[len(valuePrefix):end]

			if !variableReference.MatchString(name) {
				return "", fmt.Errorf(
					"invalid variable %s in %q: a variable name has letters, digits and _; "+
						"write $%s for a literal %s",
					rest[:end+1],
					value,
					valuePrefix,
					valuePrefix,
				)
			}

			replacement, err := lookup(name)

			if err != nil {
				return "", err
			}

			expanded.WriteString(replacement)

			index += end + 1
		default:
			expanded.WriteByte(value[index])

			index++
		}
	}

	return expanded.String(), nil
}

// expandVariables returns a copy of node, a merged configuration whose
// ${env.*} and ${project.*} variables are replaced, with the ${var.NAME}
// references of its string values replaced, and the variables of the
// environment. The plugins section is left as it is: its settings are
// resolved per plugin, by resolvePlugins.
func expandVariables(node *yaml.Node) (*yaml.Node, map[string]string, []error) {
	variables, problems := readVariables(node)

	if len(problems) > 0 {
		return node, variables, problems
	}

	node = dereference(node)

	if node == nil || node.Kind != yaml.MappingNode {
		return node, variables, nil
	}

	copied := *node
	copied.Content = slices.Clone(node.Content)

	for index := 0; index+1 < len(copied.Content); index += 2 {
		key := copied.Content[index]

		if key.Value == "plugins" {
			continue
		}

		value, errs := substituteValues(copied.Content[index+1], variables)
		copied.Content[index+1] = value

		problems = append(problems, errs...)
	}

	return &copied, variables, problems
}

// substituteValues returns a copy of node with the ${var.NAME} references
// of its string values replaced from variables. Keys stay as they are.
func substituteValues(node *yaml.Node, variables map[string]string) (*yaml.Node, []error) {
	node = dereference(node)

	if node == nil {
		return nil, nil
	}

	switch node.Kind {
	case yaml.ScalarNode:
		if node.ShortTag() != "!!str" || !HasValueReference(node.Value) {
			return node, nil
		}

		copied := *node
		value, err := expandValues(node.Value, func(name string) (string, error) {
			if value, defined := variables[name]; defined {
				return value, nil
			}

			return "", fmt.Errorf(
				"unknown variable ${var.%s}: define %s under variables%s, or write $%s for a literal %s",
				name,
				name,
				suggestion(name, slices.Sorted(maps.Keys(variables))),
				valuePrefix,
				valuePrefix,
			)
		})

		if err != nil {
			return node, []error{positioned(node, err)}
		}

		copied.Value = value

		return &copied, nil
	case yaml.MappingNode, yaml.SequenceNode:
		var problems []error

		copied := *node
		copied.Content = make([]*yaml.Node, len(node.Content))

		for index, child := range node.Content {
			if node.Kind == yaml.MappingNode && index%2 == 0 {
				copied.Content[index] = child
				continue
			}

			value, errs := substituteValues(child, variables)
			copied.Content[index] = value

			problems = append(problems, errs...)
		}

		return &copied, problems
	default:
		return node, nil
	}
}

// variableSources tells where each variable of the environment name got
// its value: the file of a defaults or overrides file, or the section of
// taito.yaml, such as variables or environments.dev.variables.
func (file File) variableSources(
	name string,
	chain []string,
	variables map[string]string,
	origins map[string]string,
) map[string]string {
	if len(variables) == 0 {
		return nil
	}

	sources := make(map[string]string, len(variables))

	for variable := range variables {
		path := []string{variablesKey, variable}
		source := variablesKey

		if origin, found := origins[variablesKey+"."+variable]; found {
			source = origin
		}

		for _, entry := range chain {
			if key, complete := walk(file.environments[entry], path); complete && key != nil {
				source = "environments." + entry + "." + variablesKey
			}
		}

		if name == LocalEnvironment && file.overrides != nil {
			if key, complete := walk(file.overrides, path); complete && key != nil {
				source = UserOverridesName
			}
		}

		sources[variable] = source
	}

	return sources
}

// credentialName recognizes variable names that look like a credential.
// Names of things that only point to one, such as a secret name or a key
// file, do not count.
func credentialName(name string) bool {
	name = strings.ToLower(name)

	for _, suffix := range []string{"_name", "_file", "_path", "_env", "_hint", "_id", "_url", "_enabled"} {
		if strings.HasSuffix(name, suffix) {
			return false
		}
	}

	for _, word := range []string{"password", "passwd", "secret", "token", "private_key", "api_key", "apikey", "credential"} {
		if strings.Contains(name, word) {
			return true
		}
	}

	return false
}

// secretName tells whether value names one of secrets, with or without the
// property of the secret, as the variable that holds the name of a secret
// does, also with a prefix such as PROJECT-ENV-, which the names of the
// Bash version had: e2e-dev-db-app.password names db-app.password.
func secretName(secrets map[string]Secret, value string) bool {
	if value == "" {
		return false
	}

	base, _, _ := strings.Cut(value, ".")

	for name := range secrets {
		own, _, _ := strings.Cut(name, ".")

		for _, candidate := range []string{value, base} {
			if candidate == name || candidate == own ||
				strings.HasSuffix(candidate, "-"+name) || strings.HasSuffix(candidate, "-"+own) {
				return true
			}
		}
	}

	return false
}

// bashSecretName is the name of a secret of the Bash version, such as
// orders-dev-db-app.password: the Kubernetes secret, a dot and the key.
var bashSecretName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*\.[A-Za-z0-9][A-Za-z0-9_-]*$`)

// secretReference tells whether a variable only names a secret by its
// name, as the db_ALIAS_ROLE_secret settings of the Bash version did: the
// name ends in _secret and the value is the name of a secret of the Bash
// version, also where taito.yaml has no secret of that name.
func secretReference(name, value string) bool {
	return strings.HasSuffix(strings.ToLower(name), "_secret") && bashSecretName.MatchString(value)
}

// VariableWarnings lists the variables of every environment whose name or
// value looks like a credential: taito.yaml is committed, and commands
// pass the variables to tools and print them in reports, so a credential
// belongs under secrets. A name alone is not reported for a variable that
// only local sets, where a default of a local service belongs, whose value
// is empty, or whose value is the name of a secret.
func (file File) VariableWarnings() []string {
	names := []string{LocalEnvironment}

	for _, sample := range file.Samples("") {
		if sample.Name != LocalEnvironment {
			names = append(names, sample.Name)
		}
	}

	reported := map[string]bool{}
	base, _ := file.ResolveBase("")

	// localOnly tells whether the entry of local sets the variable, and not
	// the root of the file.
	localOnly := func(environment, name string) bool {
		_, shared := base.Variables[name]

		return environment == LocalEnvironment && !shared
	}

	var warnings []string

	for _, environment := range names {
		config, err := file.Resolve(environment)

		if err != nil {
			continue
		}

		for _, name := range slices.Sorted(maps.Keys(config.Variables)) {
			if reported[name] {
				continue
			}

			reason := ""

			switch {
			case secretValue(config.Variables[name]):
				reason = "its value looks like a credential"
			case credentialName(name) && config.Variables[name] != "" &&
				!localOnly(environment, name) &&
				!secretName(config.Secrets, config.Variables[name]) &&
				!secretReference(name, config.Variables[name]):
				reason = "its name looks like a credential"
			default:
				continue
			}

			reported[name] = true

			warnings = append(
				warnings,
				fmt.Sprintf(
					"variable %s: %s; variables are committed, passed to tools and printed, so keep a "+
						"credential under secrets and only a default of local services here",
					name,
					reason,
				),
			)
		}
	}

	return warnings
}
