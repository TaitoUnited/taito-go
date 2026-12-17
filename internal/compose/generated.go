package compose

import (
	"fmt"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// SecretsDirectory is where Docker Compose mounts the secrets of a
// service.
const SecretsDirectory = "/run/secrets"

// Generated is the Compose file that Taito writes from the settings of
// taito.yaml and passes to Docker Compose after the Compose files of the
// project, which it is merged onto. It holds names and paths, and never a
// secret value.
type Generated struct {
	// Services are the additions, sorted by service name.
	Services []Addition
	// Secrets are the top-level secrets that the services refer to, sorted
	// by name.
	Secrets []SecretSource
}

// Addition is what Taito adds to one service.
type Addition struct {
	Service string
	// Ports are published on the loopback address of this computer.
	Ports []Port
	// Environment are variables of the container, with their values.
	Environment map[string]string
	// SecretEnvironment are variables of the container whose value is
	// that of a variable of the environment of Docker Compose, by name. A
	// command that creates no container runs without those variables,
	// and reads an empty value without a warning.
	SecretEnvironment map[string]string
	// Secrets are the files of the service under SecretsDirectory.
	Secrets []ServiceSecret
}

// Port publishes the port Target of a container as Published.
type Port struct {
	Published, Target int
}

// ServiceSecret mounts the secret Source as the file Target of
// SecretsDirectory.
type ServiceSecret struct {
	Source, Target string
}

// SecretSource is a top-level secret: the file File of this computer, or
// the value of the variable Variable of the environment of Docker Compose.
type SecretSource struct {
	Name, File, Variable string
}

// variables are the names of the variables that the addition sets, sorted.
func (addition Addition) variables() []string {
	return slices.Sorted(maps.Keys(maps.Collect(func(yield func(string, bool) bool) {
		for name := range addition.Environment {
			if !yield(name, true) {
				return
			}
		}

		for name := range addition.SecretEnvironment {
			if !yield(name, true) {
				return
			}
		}
	})))
}

// Empty tells whether there is nothing to add.
func (generated Generated) Empty() bool {
	return len(generated.Services) == 0
}

// LoopbackAddress is where the ports of Generated are published.
const LoopbackAddress = "127.0.0.1"

// escape keeps Docker Compose from reading a $ of a value as a variable.
func escape(value string) string {
	return strings.ReplaceAll(value, "$", "$$")
}

// YAML returns the Compose file, with header as the comment at its top.
func (generated Generated) YAML(header string) ([]byte, error) {
	services := &yaml.Node{Kind: yaml.MappingNode}

	for _, addition := range generated.Services {
		service := &yaml.Node{Kind: yaml.MappingNode}

		if len(addition.Ports) > 0 {
			ports := &yaml.Node{Kind: yaml.SequenceNode}

			for _, port := range addition.Ports {
				ports.Content = append(ports.Content, text(fmt.Sprintf(
					"%s:%d:%d", LoopbackAddress, port.Published, port.Target,
				)))
			}

			service.Content = append(service.Content, text("ports"), ports)
		}

		if len(addition.Environment)+len(addition.SecretEnvironment) > 0 {
			environment := &yaml.Node{Kind: yaml.MappingNode}

			for _, name := range addition.variables() {
				value := text("${" + addition.SecretEnvironment[name] + ":-}")

				if given, literal := addition.Environment[name]; literal {
					value = text(escape(given))
				}

				environment.Content = append(environment.Content, text(name), value)
			}

			service.Content = append(service.Content, text("environment"), environment)
		}

		if len(addition.Secrets) > 0 {
			secrets := &yaml.Node{Kind: yaml.SequenceNode}

			for _, secret := range addition.Secrets {
				secrets.Content = append(secrets.Content, &yaml.Node{
					Kind: yaml.MappingNode,
					Content: []*yaml.Node{
						text("source"), text(secret.Source),
						text("target"), text(secret.Target),
					},
				})
			}

			service.Content = append(service.Content, text("secrets"), secrets)
		}

		services.Content = append(services.Content, text(addition.Service), service)
	}

	document := &yaml.Node{
		Kind:        yaml.MappingNode,
		HeadComment: header,
		Content:     []*yaml.Node{text("services"), services},
	}

	if len(generated.Secrets) > 0 {
		secrets := &yaml.Node{Kind: yaml.MappingNode}

		for _, secret := range generated.Secrets {
			source := []*yaml.Node{text("file"), text(escape(secret.File))}

			if secret.File == "" {
				source = []*yaml.Node{text("environment"), text(secret.Variable)}
			}

			secrets.Content = append(
				secrets.Content,
				text(secret.Name),
				&yaml.Node{Kind: yaml.MappingNode, Content: source},
			)
		}

		document.Content = append(document.Content, text("secrets"), secrets)
	}

	var out strings.Builder

	encoder := yaml.NewEncoder(&out)
	encoder.SetIndent(2)

	if err := encoder.Encode(document); err != nil {
		return nil, fmt.Errorf("write the generated Compose file: %w", err)
	}

	if err := encoder.Close(); err != nil {
		return nil, fmt.Errorf("write the generated Compose file: %w", err)
	}

	return []byte(out.String()), nil
}

// text is a string of the generated file, quoted so that YAML does not
// read it as another type, such as a number or a boolean.
func text(value string) *yaml.Node {
	node := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value}

	var plain any

	if yaml.Unmarshal([]byte(value), &plain) != nil {
		node.Style = yaml.DoubleQuotedStyle
	} else if _, isText := plain.(string); !isText {
		node.Style = yaml.DoubleQuotedStyle
	}

	return node
}

// File is a Compose file of the project, as Overlap reads it.
type File struct {
	// Name is the path of the file as messages give it.
	Name string
	Data []byte
}

// Overlap compares the additions with the Compose files of the project,
// read without Docker and without their variables, and returns a problem
// for each thing that both set: Docker Compose would let the generated
// file win, or add a second port or secret, without a word. It also
// returns a problem for a service that no file defines. setting names the
// setting of taito.yaml of a service in the messages, such as
// compose.services.NAME. A file that is not YAML is an error.
func (generated Generated) Overlap(
	files []File,
	setting func(service string) string,
) ([]string, error) {
	type document struct {
		Services map[string]map[string]any `yaml:"services"`
		Secrets  map[string]any            `yaml:"secrets"`
	}

	documents := make([]document, len(files))

	for index, file := range files {
		if err := yaml.Unmarshal(file.Data, &documents[index]); err != nil {
			return nil, fmt.Errorf("read the Compose file %s: %w", file.Name, err)
		}
	}

	var problems []string

	for _, secret := range generated.Secrets {
		for index, file := range files {
			if _, defined := documents[index].Secrets[secret.Name]; defined {
				problems = append(problems, fmt.Sprintf(
					"%s defines the secret %s, which Taito defines for the services that get it: "+
						"remove it from the file, or the secret from the services under compose.services",
					file.Name, secret.Name,
				))
			}
		}
	}

	for _, addition := range generated.Services {
		defined := false

		for index, file := range files {
			service, found := documents[index].Services[addition.Service]

			if !found {
				continue
			}

			defined = true
			where := fmt.Sprintf("%s: the service %s", file.Name, addition.Service)
			own := setting(addition.Service)

			for _, name := range environmentNames(service["environment"]) {
				if slices.Contains(addition.variables(), name) {
					problems = append(problems, fmt.Sprintf(
						"%s sets the variable %s, which %s sets too: remove one of them",
						where, name, own,
					))
				}
			}

			for _, target := range secretTargets(service["secrets"]) {
				if slices.ContainsFunc(addition.Secrets, func(secret ServiceSecret) bool {
					return secret.Target == target
				}) {
					problems = append(problems, fmt.Sprintf(
						"%s has the secret file %s/%s, which %s adds too: remove one of them",
						where, SecretsDirectory, target, own,
					))
				}
			}

			for _, target := range portTargets(service["ports"]) {
				if slices.ContainsFunc(addition.Ports, func(port Port) bool {
					return strconv.Itoa(port.Target) == target
				}) {
					problems = append(problems, fmt.Sprintf(
						"%s publishes the port %s, which %s publishes too: remove one of them",
						where, target, own,
					))
				}
			}
		}

		if !defined && len(files) > 0 {
			problems = append(problems, fmt.Sprintf(
				"%s names the service %s, which the Compose files do not define: %s",
				setting(addition.Service), addition.Service, fileNames(files),
			))
		}
	}

	return problems, nil
}

func fileNames(files []File) string {
	names := make([]string, len(files))

	for index, file := range files {
		names[index] = file.Name
	}

	return strings.Join(names, ", ")
}

// environmentNames are the variables of the environment of a service, in
// its mapping or its list form.
func environmentNames(environment any) []string {
	var names []string

	switch entries := environment.(type) {
	case map[string]any:
		names = slices.Sorted(maps.Keys(entries))
	case []any:
		for _, entry := range entries {
			if text, isText := entry.(string); isText {
				name, _, _ := strings.Cut(text, "=")
				names = append(names, strings.TrimSpace(name))
			}
		}
	}

	return names
}

// secretTargets are the file names under SecretsDirectory of the secrets
// of a service, in their short or long form. A secret with a target
// elsewhere is left out.
func secretTargets(secrets any) []string {
	entries, _ := secrets.([]any)

	var targets []string

	for _, entry := range entries {
		switch secret := entry.(type) {
		case string:
			targets = append(targets, secret)
		case map[string]any:
			source, _ := secret["source"].(string)
			target, _ := secret["target"].(string)

			switch {
			case target == "":
				targets = append(targets, source)
			case !strings.Contains(target, "/"):
				targets = append(targets, target)
			case path.Dir(path.Clean(target)) == SecretsDirectory:
				targets = append(targets, path.Base(target))
			}
		}
	}

	return targets
}

// portTargets are the container ports that a service publishes, as the
// file writes them, in the short form [HOST:][PUBLISHED:]TARGET[/PROTOCOL]
// or the long form.
func portTargets(ports any) []string {
	entries, _ := ports.([]any)

	var targets []string

	for _, entry := range entries {
		switch port := entry.(type) {
		case int:
			targets = append(targets, strconv.Itoa(port))
		case string:
			target, _, _ := strings.Cut(port, "/")
			targets = append(targets, target[strings.LastIndex(target, ":")+1:])
		case map[string]any:
			switch target := port["target"].(type) {
			case int:
				targets = append(targets, strconv.Itoa(target))
			case string:
				targets = append(targets, target)
			}
		}
	}

	return targets
}
