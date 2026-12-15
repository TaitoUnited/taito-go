package project

import (
	"fmt"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// SecretDefaults gives the store of the secrets that name none, and the
// settings that the secrets of each store share. A secret that sets none of
// `kubernetes`, `google`, `aws`, `file` and `plugin` is stored in `store`
// with the settings of that store here, as if it set them itself; a secret
// that sets a store takes the settings of that store here that it does not
// set. The settings may name the secret with `${secret.name}`,
// `${secret.group}` and `${secret.property}`.
type SecretDefaults struct {
	// Store is the store of the secrets that set none themselves:
	// `kubernetes`, `google`, `aws`, `file` or `plugin`. Its settings must be
	// set here too.
	Store string `yaml:"store,omitempty" schema:"enum=kubernetes|google|aws|file|plugin" default:"none: every secret sets its store"`
	// Kubernetes holds the settings that the secrets in Kubernetes secrets
	// share, such as `name: ${project.name}-${env.name}-${secret.group}` and
	// `key: ${secret.property}`.
	Kubernetes *KubernetesSecret `yaml:"kubernetes,omitempty"`
	// Google holds the settings that the secrets in Google Secret Manager
	// share, such as `project: my-project-dev` and `name:
	// my-project-dev-${secret.name}`.
	Google *GoogleSecret `yaml:"google,omitempty"`
	// AWS holds the settings that the secrets in AWS Secrets Manager or the
	// SSM Parameter Store share, such as `region`, `profile` and `name:
	// /my-project/dev/${secret.name}`.
	AWS *AWSSecret `yaml:"aws,omitempty"`
	// File holds the settings that the secrets in files share, such as
	// `path: secrets/local/${secret.name}`.
	File *FileSecret `yaml:"file,omitempty"`
	// Plugin holds the settings that the secrets in the store of a plugin
	// share, such as `store` and `location`.
	Plugin *PluginSecret `yaml:"plugin,omitempty"`
}

// secretStores are the keys of the stores of a secret, in the order of
// Secret.
var secretStores = []string{"kubernetes", "google", "aws", "file", "plugin"}

// The variables of the store settings of a secret: the name of its entry
// under secrets, such as storage.accessKeyId, and the parts before and
// after its first dot, as Taito CLI (Bash) split a name into the name of a
// secret and a key in it (storage and accessKeyId). A name without a dot is
// both. The forms that start with `$${secret.` stay literal, without one
// `$`.
const (
	secretVariablePrefix  = "${secret."
	escapedSecretVariable = "$${secret."
	// SecretNameVariable is the name of the entry of the secret.
	SecretNameVariable = "${secret.name}"
	// SecretGroupVariable is the part of the name before its first dot.
	SecretGroupVariable = "${secret.group}"
	// SecretPropertyVariable is the part of the name after its first dot.
	SecretPropertyVariable = "${secret.property}"
)

// splitSecretName splits the name of a secret entry at its first dot; a
// name without a dot is both parts.
func splitSecretName(name string) (group, property string) {
	group, property, found := strings.Cut(name, ".")

	if !found {
		property = group
	}

	return group, property
}

// expandSecretVariables replaces the ${secret.*} variables of value with
// the parts of name, the name of a secret entry.
func expandSecretVariables(value, name string) (string, error) {
	if !strings.Contains(value, secretVariablePrefix) {
		return value, nil
	}

	group, property := splitSecretName(name)

	var expanded strings.Builder

	for index := 0; index < len(value); {
		rest := value[index:]

		switch {
		case strings.HasPrefix(rest, escapedSecretVariable):
			expanded.WriteString(secretVariablePrefix)

			index += len(escapedSecretVariable)
		case strings.HasPrefix(rest, secretVariablePrefix):
			end := strings.IndexByte(rest, '}')

			if end < 0 {
				return "", fmt.Errorf(
					"%q has %s without a closing }; write $%s for a literal %s",
					value,
					secretVariablePrefix,
					secretVariablePrefix,
					secretVariablePrefix,
				)
			}

			switch variable := rest[:end+1]; variable {
			case SecretNameVariable:
				expanded.WriteString(name)
			case SecretGroupVariable:
				expanded.WriteString(group)
			case SecretPropertyVariable:
				expanded.WriteString(property)
			default:
				return "", fmt.Errorf(
					"unknown variable %s in %q: use %s, %s or %s, or $%s for a literal %s",
					variable,
					value,
					SecretNameVariable,
					SecretGroupVariable,
					SecretPropertyVariable,
					secretVariablePrefix,
					secretVariablePrefix,
				)
			}

			index += end + 1
		default:
			expanded.WriteByte(value[index])

			index++
		}
	}

	return expanded.String(), nil
}

// applySecretDefaults returns node, a configuration whose environment
// variables are replaced, with secretDefaults applied to each entry of
// secrets, as if the entry set those settings itself, and the ${secret.*}
// variables of the store settings of every entry replaced. It does not
// change node. from lists, by secret, the settings that came from
// secretDefaults, such as store and google.project.
func applySecretDefaults(node *yaml.Node) (*yaml.Node, map[string][]string, []error) {
	node = dereference(node)

	if node == nil || node.Kind != yaml.MappingNode {
		return node, nil, nil
	}

	defaults := dereference(mappingValue(node, "secretDefaults"))

	if defaults != nil && defaults.Kind != yaml.MappingNode {
		// checkFields reports a value that is no mapping.
		defaults = nil
	}

	problems := checkSecretDefaults(defaults)
	index := keyIndex(node, "secrets")

	if index < 0 {
		return node, nil, problems
	}

	secrets := dereference(node.Content[index+1])

	if secrets == nil || secrets.Kind != yaml.MappingNode {
		return node, nil, problems
	}

	store := ""

	if value := dereference(mappingValue(defaults, "store")); value != nil &&
		value.Kind == yaml.ScalarNode && slices.Contains(secretStores, value.Value) {
		store = value.Value
	}

	resolved := *secrets
	resolved.Content = slices.Clone(secrets.Content)
	from := map[string][]string{}

	for entryIndex := 0; entryIndex+1 < len(resolved.Content); entryIndex += 2 {
		key, value := resolved.Content[entryIndex], dereference(resolved.Content[entryIndex+1])

		if isNull(value) {
			problems = append(problems, positioned(key, fmt.Errorf(
				"secrets entry %q is empty: write %s: {} for a secret that takes its store from secretDefaults",
				key.Value,
				key.Value,
			)))

			continue
		}

		if value == nil || value.Kind != yaml.MappingNode {
			continue
		}

		entry, taken, errs := applyToSecret(key.Value, value, defaults, store)
		resolved.Content[entryIndex+1] = entry

		problems = append(problems, errs...)

		if len(taken) > 0 {
			from[key.Value] = taken
		}
	}

	copied := *node
	copied.Content = slices.Clone(node.Content)
	copied.Content[index+1] = &resolved

	return &copied, from, problems
}

// applyToSecret applies defaults, the secretDefaults section, to value, the
// entry of secret name, whose store is store when it sets none, and
// replaces the variables of its store settings. It returns the settings
// that came from defaults.
func applyToSecret(
	name string,
	value, defaults *yaml.Node,
	store string,
) (*yaml.Node, []string, []error) {
	var present []string

	for _, kind := range secretStores {
		if block := dereference(mappingValue(value, kind)); block != nil && !isNull(block) {
			present = append(present, kind)
		}
	}

	var taken []string

	entry := *value
	entry.Content = slices.Clone(value.Content)

	switch {
	case len(present) == 0 && store != "":
		present = []string{store}

		taken = append(taken, "store")

		entry.Content = append(
			entry.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: store},
			&yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"},
		)
	case len(present) != 1:
		// Validation reports a secret without a store, or with several.
		return &entry, nil, nil
	}

	kind := present[0]
	at := keyIndex(&entry, kind)
	block := dereference(entry.Content[at+1])

	if shared := dereference(mappingValue(defaults, kind)); shared != nil &&
		shared.Kind == yaml.MappingNode && block.Kind == yaml.MappingNode {
		for field := 0; field+1 < len(shared.Content); field += 2 {
			if keyIndex(block, shared.Content[field].Value) < 0 &&
				!isNull(dereference(shared.Content[field+1])) {
				taken = append(taken, kind+"."+shared.Content[field].Value)
			}
		}

		block = merge(copyKeys(shared), block)
	}

	if block.Kind != yaml.MappingNode {
		return &entry, taken, nil
	}

	expanded := *block
	expanded.Content = slices.Clone(block.Content)

	var problems []error

	for field := 0; field+1 < len(expanded.Content); field += 2 {
		scalar := dereference(expanded.Content[field+1])

		if scalar == nil || scalar.Kind != yaml.ScalarNode || scalar.ShortTag() != "!!str" {
			continue
		}

		text, err := expandSecretVariables(scalar.Value, name)

		switch {
		case err != nil && slices.Contains(taken, kind+"."+expanded.Content[field].Value):
			// checkSecretDefaults reports the setting of secretDefaults.
			continue
		case err != nil:
			problems = append(problems, positioned(
				expanded.Content[field],
				fmt.Errorf(
					"secrets entry %q, %s.%s: %w",
					name,
					kind,
					expanded.Content[field].Value,
					err,
				),
			))

			continue
		}

		copied := *scalar
		copied.Value = text
		expanded.Content[field+1] = &copied
	}

	entry.Content[at+1] = &expanded

	return &entry, taken, problems
}

// copyKeys returns a copy of mapping with copies of its keys, so that the
// settings that secretDefaults gives a secret are not taken for settings
// that the file of secretDefaults set at that secret.
func copyKeys(mapping *yaml.Node) *yaml.Node {
	copied := *mapping
	copied.Content = slices.Clone(mapping.Content)

	for index := 0; index < len(copied.Content); index += 2 {
		key := *copied.Content[index]
		copied.Content[index] = &key
	}

	return &copied
}

// checkSecretDefaults reports the problems of the secretDefaults section
// that no secret may show: a store that is unknown, or whose settings are
// missing, and variables that are not ${secret.*} variables.
func checkSecretDefaults(defaults *yaml.Node) []error {
	if defaults == nil {
		return nil
	}

	var problems []error

	if index := keyIndex(defaults, "store"); index >= 0 {
		key, value := defaults.Content[index], dereference(defaults.Content[index+1])

		switch {
		case isNull(value):
		case value.Kind != yaml.ScalarNode || !slices.Contains(secretStores, value.Value):
			problems = append(problems, positioned(key, fmt.Errorf(
				"secretDefaults.store must be one of %s",
				strings.Join(secretStores, ", "),
			)))
		case isNull(dereference(mappingValue(defaults, value.Value))) ||
			mappingValue(defaults, value.Value) == nil:
			problems = append(problems, positioned(key, fmt.Errorf(
				"secretDefaults.store is %s, but secretDefaults.%s is not set: "+
					"add the settings that the secrets in that store share, such as %s",
				value.Value,
				value.Value,
				map[string]string{
					"kubernetes": "name: ${project.name}-${env.name}-${secret.group} and key: ${secret.property}",
					"google":     "project and name: ${project.name}-${env.name}-${secret.name}",
					"aws":        "region and name: /${project.name}/${env.name}/${secret.name}",
					"file":       "path: secrets/${env.name}/${secret.name}",
					"plugin":     "the store of the plugin",
				}[value.Value],
			)))
		}
	}

	for _, kind := range secretStores {
		block := dereference(mappingValue(defaults, kind))

		if block == nil || block.Kind != yaml.MappingNode {
			continue
		}

		for field := 0; field+1 < len(block.Content); field += 2 {
			scalar := dereference(block.Content[field+1])

			if scalar == nil || scalar.Kind != yaml.ScalarNode || scalar.ShortTag() != "!!str" {
				continue
			}

			if _, err := expandSecretVariables(scalar.Value, "group.property"); err != nil {
				problems = append(problems, positioned(block.Content[field],
					fmt.Errorf("secretDefaults.%s.%s: %w", kind, block.Content[field].Value, err)))
			}
		}
	}

	return problems
}

// secretStoreOf names the store that ref sets, such as google, or is
// empty.
func secretStoreOf(ref Secret) string {
	for index, set := range []bool{
		ref.Kubernetes != nil, ref.Google != nil, ref.AWS != nil, ref.File != nil, ref.Plugin != nil,
	} {
		if set {
			return secretStores[index]
		}
	}

	return ""
}
