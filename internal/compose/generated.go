package compose

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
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
	// Networks are networks of other Compose projects that services join,
	// sorted by key.
	Networks []ExternalNetwork
}

// ExternalNetwork is a network that exists outside the Compose project:
// Key is its name in the Compose file, and Name its name in Docker.
type ExternalNetwork struct {
	Key, Name string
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
	// Replace are the ports of the service in the Compose files, moved for
	// a worktree (Shifted). With them the ports of the generated file
	// replace those of the Compose files, and are Replace and then Ports.
	Replace []*yaml.Node
	// Off runs no container of the service: another Compose project runs
	// it for this one.
	Off bool
	// Networks are the networks that the service joins, by key, next to
	// those of the Compose files. The files merge them: a service that
	// names no network there needs "default" here to stay on it.
	Networks []string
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

		if len(addition.Ports)+len(addition.Replace) > 0 {
			ports := &yaml.Node{Kind: yaml.SequenceNode}

			if len(addition.Replace) > 0 {
				ports.Tag = OverrideTag
				ports.Content = append(ports.Content, addition.Replace...)
			}

			for _, port := range addition.Ports {
				ports.Content = append(ports.Content, text(fmt.Sprintf(
					"%s:%d:%d", LoopbackAddress, port.Published, port.Target,
				)))
			}

			service.Content = append(service.Content, text("ports"), ports)
		}

		if addition.Off {
			service.Content = append(service.Content, text("scale"), &yaml.Node{
				Kind: yaml.ScalarNode, Tag: "!!int", Value: "0",
			})
		}

		if len(addition.Networks) > 0 {
			networks := &yaml.Node{Kind: yaml.MappingNode}

			for _, key := range addition.Networks {
				networks.Content = append(
					networks.Content,
					text(key),
					&yaml.Node{Kind: yaml.MappingNode},
				)
			}

			service.Content = append(service.Content, text("networks"), networks)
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

	if len(generated.Networks) > 0 {
		networks := &yaml.Node{Kind: yaml.MappingNode}

		for _, network := range generated.Networks {
			networks.Content = append(networks.Content, text(network.Key), &yaml.Node{
				Kind: yaml.MappingNode,
				Content: []*yaml.Node{
					text("external"), {Kind: yaml.ScalarNode, Tag: "!!bool", Value: "true"},
					text("name"), text(network.Name),
				},
			})
		}

		document.Content = append(document.Content, text("networks"), networks)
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
	// Directory is where Compose resolves the paths of the file, for the
	// env_file of a service. Without it no env_file is read.
	Directory string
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

	// Compose merges every YAML document of a file, so each is read as
	// a file of its own.
	var documents []document

	all := files
	files = nil

	for _, file := range all {
		roots, err := Documents(file.Data)

		if err != nil {
			return nil, fmt.Errorf("read the Compose file %s: %w", file.Name, err)
		}

		for _, root := range roots {
			var decoded document

			if err := root.Decode(&decoded); err != nil {
				return nil, fmt.Errorf("read the Compose file %s: %w", file.Name, err)
			}

			documents = append(documents, decoded)
			files = append(files, file)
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

				if other := exclusiveVariable(name); slices.Contains(addition.variables(), other) {
					problems = append(problems, fmt.Sprintf(
						"%s sets the variable %s, and %s sets %s: the image accepts only one of "+
							"the two, so remove one of them",
						where, name, own, other,
					))
				}
			}

			for _, source := range envFiles(service["env_file"]) {
				for _, name := range envFileNames(file, source) {
					if slices.Contains(addition.variables(), name) {
						problems = append(problems, fmt.Sprintf(
							"%s gets the variable %s from the env_file %s, which %s sets too: "+
								"remove one of them",
							where, name, source, own,
						))
					}
				}
			}

			for _, target := range mountTargets(service["volumes"]) {
				if path.Dir(target) != SecretsDirectory {
					continue
				}

				if slices.ContainsFunc(addition.Secrets, func(secret ServiceSecret) bool {
					return secret.Target == path.Base(target)
				}) {
					problems = append(problems, fmt.Sprintf(
						"%s mounts a volume at %s, where %s adds a secret file: remove one of them",
						where, target, own,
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
	var names []string

	for _, file := range files {
		if !slices.Contains(names, file.Name) {
			names = append(names, file.Name)
		}
	}

	return strings.Join(names, ", ")
}

// Documents returns the root of each YAML document of a Compose file
// that has content. Docker Compose merges them in their order, as it
// merges files.
func Documents(data []byte) ([]*yaml.Node, error) {
	var roots []*yaml.Node

	decoder := yaml.NewDecoder(bytes.NewReader(data))

	for {
		var document yaml.Node

		err := decoder.Decode(&document)

		if errors.Is(err, io.EOF) {
			return roots, nil
		}

		if err != nil {
			return nil, err
		}

		if len(document.Content) > 0 {
			roots = append(roots, document.Content[0])
		}
	}
}

// exclusivePrefixes start the names of the variables of the official
// database images, which accept a value either in NAME or, as the path of
// a file, in NAME_FILE.
var exclusivePrefixes = []string{"POSTGRES_", "MYSQL_", "MARIADB_"}

// exclusiveVariable returns the variable that a database image refuses
// next to name: NAME_FILE for NAME and the reverse, or "" for a variable
// of something else.
func exclusiveVariable(name string) string {
	if !slices.ContainsFunc(exclusivePrefixes, func(prefix string) bool {
		return strings.HasPrefix(name, prefix)
	}) {
		return ""
	}

	if base, isFile := strings.CutSuffix(name, "_FILE"); isFile {
		return base
	}

	return name + "_FILE"
}

// envFiles are the paths of the env_file of a service, in its forms: a
// path, a list of paths, or a list of mappings with a path.
func envFiles(setting any) []string {
	var paths []string

	switch entries := setting.(type) {
	case string:
		paths = append(paths, entries)
	case []any:
		for _, entry := range entries {
			switch file := entry.(type) {
			case string:
				paths = append(paths, file)
			case map[string]any:
				if name, isText := file["path"].(string); isText {
					paths = append(paths, name)
				}
			}
		}
	}

	return paths
}

// envFileNames are the variables that the env_file source of a service of
// file sets. A file that is missing, or whose path has a variable or
// leaves the directory of the Compose files, sets none that is known.
func envFileNames(file File, source string) []string {
	if file.Directory == "" || strings.Contains(source, "$") || !filepath.IsLocal(source) {
		return nil
	}

	data, err := os.ReadFile(filepath.Join(file.Directory, filepath.FromSlash(source)))

	if err != nil {
		return nil
	}

	var names []string

	for line := range strings.Lines(string(data)) {
		line = strings.TrimPrefix(strings.TrimSpace(line), "export ")
		name, _, assigned := strings.Cut(line, "=")

		if assigned && !strings.HasPrefix(line, "#") {
			names = append(names, strings.TrimSpace(name))
		}
	}

	return names
}

// mountTargets are the paths in the container of the volumes of a
// service, in the short form SOURCE:TARGET[:MODE] or the long form.
func mountTargets(volumes any) []string {
	entries, _ := volumes.([]any)

	var targets []string

	for _, entry := range entries {
		switch volume := entry.(type) {
		case string:
			if parts := PortParts(volume); len(parts) > 1 {
				targets = append(targets, path.Clean(parts[1]))
			}
		case map[string]any:
			if target, isText := volume["target"].(string); isText {
				targets = append(targets, path.Clean(target))
			}
		}
	}

	return targets
}

// PortParts splits the short form of a port or a volume of a Compose file
// at its colons, and leaves those inside a ${NAME:-default} whole.
func PortParts(text string) []string {
	var parts []string

	depth, start := 0, 0

	for index, character := range text {
		switch {
		case character == '{':
			depth++
		case character == '}' && depth > 0:
			depth--
		case character == ':' && depth == 0:
			parts = append(parts, text[start:index])
			start = index + 1
		}
	}

	return append(parts, text[start:])
}

// defaulted matches a part that is one variable with a default value.
var defaulted = regexp.MustCompile(`^\$\{[A-Za-z_][A-Za-z0-9_]*:?-([^}]*)\}$`)

// PortValue returns a part of a port as a number is written: the default
// of a part that is ${NAME:-default}, and the part itself otherwise.
func PortValue(part string) string {
	if match := defaulted.FindStringSubmatch(part); match != nil {
		return match[1]
	}

	return part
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
			parts := PortParts(port)
			target, _, _ := strings.Cut(parts[len(parts)-1], "/")
			targets = append(targets, PortValue(target))
		case map[string]any:
			switch target := port["target"].(type) {
			case int:
				targets = append(targets, strconv.Itoa(target))
			case string:
				targets = append(targets, PortValue(target))
			}
		}
	}

	return targets
}
