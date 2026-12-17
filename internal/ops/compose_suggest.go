package ops

import (
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/TaitoUnited/taito-go/internal/compose"
	"github.com/TaitoUnited/taito-go/internal/project"
)

// ComposeSuggestion is how a project could move settings that its Compose
// files repeat to compose.services: the entries to add to taito.yaml, and
// the lines of the Compose files that they replace.
type ComposeSuggestion struct {
	// Services are the entries of compose.services, by service name,
	// merged with the ones that taito.yaml has already.
	Services map[string]project.ComposeService
	// Removals are the lines to remove from the Compose files.
	Removals []ComposeRemoval
}

// ComposeRemoval is a part of a Compose file that an entry of
// compose.services replaces.
type ComposeRemoval struct {
	// File is the Compose file, relative to the project root, and Line
	// and Last the first and last line of the part, from 1.
	File       string
	Line, Last int
	// What names the part, such as "the secret api-key of server".
	What string
	// Manual tells that the part shares its lines with something that
	// stays, such as an entry of a list written on one line, so that only
	// a person can remove it.
	Manual bool
}

// imageVariables are the variables of the official database images that
// databaseVariables sets.
var imageVariables = []string{
	"POSTGRES_DB", "POSTGRES_USER", "POSTGRES_PASSWORD", "POSTGRES_PASSWORD_FILE",
	"MYSQL_DATABASE", "MYSQL_USER", "MYSQL_PASSWORD", "MYSQL_PASSWORD_FILE",
	"MYSQL_ROOT_PASSWORD", "MYSQL_ROOT_PASSWORD_FILE",
	"MARIADB_DATABASE", "MARIADB_USER", "MARIADB_PASSWORD", "MARIADB_PASSWORD_FILE",
	"MARIADB_ROOT_PASSWORD", "MARIADB_ROOT_PASSWORD_FILE",
}

// SuggestComposeServices reads the Compose files of config and finds what
// compose.services could provide instead: the secrets of services whose
// files are those of file secrets of taito.yaml, and the published port of
// a service that runs a database of taito.yaml. It changes nothing.
func SuggestComposeServices(config project.Effective) (ComposeSuggestion, error) {
	suggestion := ComposeSuggestion{Services: map[string]project.ComposeService{}}

	if config.Compose == nil {
		return suggestion, fmt.Errorf("configure compose in %s first", config.Path)
	}

	files := config.Compose.Files

	if len(files) == 0 {
		files = DefaultComposeFiles(config.Directory)
	}

	// The variables that Taito gives Docker Compose, for the paths of the
	// secret files.
	variables := map[string]string{}

	for _, entry := range ProjectEnvironment(config, "") {
		name, value, _ := strings.Cut(entry, "=")
		variables[name] = value
	}

	stores := map[string]string{}

	for alias, secret := range config.Secrets {
		if secret.File != nil {
			stores[filepath.Join(config.Directory, filepath.FromSlash(secret.File.Path))] = alias
		}
	}

	entry := func(service string) project.ComposeService {
		if known, found := suggestion.Services[service]; found {
			return known
		}

		if config.Compose.Services != nil {
			return config.Compose.Services[service]
		}

		return project.ComposeService{}
	}

	// Compose resolves the paths of a file against the directory of the
	// first one.
	base := config.Directory

	if len(files) > 0 {
		base = filepath.Dir(filepath.Join(config.Directory, filepath.FromSlash(files[0])))
	}

	type document struct {
		file string
		data []byte
		last int
		root *yaml.Node
	}

	var documents []document

	for _, file := range files {
		data, err := os.ReadFile(filepath.Join(config.Directory, filepath.FromSlash(file)))

		if err != nil {
			return suggestion, fmt.Errorf("read the Compose file %s: %w", file, err)
		}

		roots, err := compose.Documents(data)

		if err != nil {
			return suggestion, fmt.Errorf("read the Compose file %s: %w", file, err)
		}

		for _, root := range roots {
			documents = append(documents, document{
				file: file, data: data, last: strings.Count(string(data), "\n") + 1, root: root,
			})
		}
	}

	// The top-level secrets whose file is that of a file secret, in any
	// of the files: a service of one file may get a secret of another.
	aliases := map[string]string{}

	for _, document := range documents {
		secrets := child(document.root, "secrets")

		for index, name := range keys(secrets) {
			source := child(secrets.Content[2*index+1], "file")

			if source == nil {
				continue
			}

			location := expandVariables(source.Value, variables)

			if !filepath.IsAbs(location) {
				location = filepath.Join(base, filepath.FromSlash(location))
			}

			if alias, found := stores[filepath.Clean(location)]; found {
				aliases[name] = alias
			} else {
				delete(aliases, name)
			}
		}
	}

	// An image is built with a secret under its name in the Compose file,
	// so such a secret stays where it is.
	for _, document := range documents {
		services := child(document.root, "services")

		for index := range keys(services) {
			list := child(child(services.Content[2*index+1], "build"), "secrets")

			if list == nil {
				continue
			}

			for _, item := range list.Content {
				source, _ := secretOf(item)
				delete(aliases, source)
			}
		}
	}

	// The top-level secrets that something keeps using.
	used := map[string]bool{}

	for _, document := range documents {
		file, last := document.file, document.last
		services := child(document.root, "services")

		for index, name := range keys(services) {
			service := services.Content[2*index+1]
			current := entry(name)
			// The lines of a service that is written on one line hold
			// more than the part to remove.
			inline := service.Style&yaml.FlowStyle != 0

			if key, list := entryOf(service, "secrets"); list != nil &&
				list.Kind == yaml.SequenceNode {
				var moved []ComposeRemoval

				for _, item := range list.Content {
					source, target := secretOf(item)
					alias, known := aliases[source]

					if !known || target == "" {
						// The service keeps the top-level secret.
						used[source] = true
						continue
					}

					if current.SecretFiles == nil {
						current.SecretFiles = map[string]string{}
					}

					current.SecretFiles[target] = alias
					suggestion.Services[name] = current
					moved = append(moved, ComposeRemoval{
						File: file, Line: item.Line, Last: lastLine(item, last),
						What: fmt.Sprintf("the secret %s of the service %s", source, name),
					})
				}

				suggestion.Removals = append(suggestion.Removals, listRemovals(
					file, key, list, len(list.Content), moved,
					"secrets of the service "+name+", which is left empty", last, inline,
				)...)
			}

			database := databaseOf(config, name)

			// Another file may have given the service its database
			// already, and publish the port in this one.
			if database == "" || current.Database != "" && current.Database != database {
				continue
			}

			db := config.Databases[database]
			_, published := db.ClientEndpoint()
			// taito.yaml may have the database of the service already.
			configured := config.Compose.Services[name].Database == database
			current.Database = database

			if environment := child(service, "environment"); environment != nil && !configured {
				generated := compose.Generated{Services: []compose.Addition{{
					Service: name, Environment: imageVariableSet(),
				}}}
				problems, _ := generated.Overlap(
					[]compose.File{{Name: file, Data: document.data}},
					func(string) string { return "" },
				)

				// The file sets the variables of the image itself.
				if len(problems) > 0 {
					keep := false
					current.DatabaseVariables = &keep
				}
			}

			if !configured {
				suggestion.Services[name] = current
			}

			if key, ports := entryOf(service, "ports"); ports != nil &&
				ports.Kind == yaml.SequenceNode {
				var moved []ComposeRemoval

				for _, item := range ports.Content {
					if publishedPort(item) == strconv.Itoa(published) {
						moved = append(moved, ComposeRemoval{
							File: file, Line: item.Line, Last: lastLine(item, last),
							What: fmt.Sprintf("the port %d of the service %s", published, name),
						})
					}
				}

				suggestion.Removals = append(suggestion.Removals, listRemovals(
					file, key, ports, len(ports.Content), moved,
					"ports of the service "+name+", which is left empty", last, inline,
				)...)
			}
		}
	}

	for _, document := range documents {
		file, last := document.file, document.last
		key, secrets := entryOf(document.root, "secrets")

		var moved []ComposeRemoval

		for index, name := range keys(secrets) {
			if _, known := aliases[name]; !known || used[name] {
				continue
			}

			name, value := secrets.Content[2*index], secrets.Content[2*index+1]
			stop := last

			if 2*index+2 < len(secrets.Content) {
				stop = secrets.Content[2*index+2].Line - 1
			}

			moved = append(moved, ComposeRemoval{
				File: file,
				Line: name.Line,
				Last: max(name.Line, lastLine(value, stop)),
				What: "the secret " + name.Value + " under secrets",
			})
		}

		if key != nil {
			suggestion.Removals = append(suggestion.Removals, listRemovals(
				file, key, secrets, len(keys(secrets)), moved,
				"secrets, which is left empty", last, document.root.Style&yaml.FlowStyle != 0,
			)...)
		}
	}

	slices.SortFunc(suggestion.Removals, func(a, b ComposeRemoval) int {
		if a.File != b.File {
			return strings.Compare(a.File, b.File)
		}

		return a.Line - b.Line
	})

	return suggestion, nil
}

func imageVariableSet() map[string]string {
	set := map[string]string{}

	for _, name := range imageVariables {
		set[name] = ""
	}

	return set
}

// databaseOf returns the local database of config that the Compose
// service name runs: the one whose host is the service, or "".
func databaseOf(config project.Effective, service string) string {
	for _, name := range slices.Sorted(maps.Keys(config.Databases)) {
		db := config.Databases[name]

		if db.Host == service && !db.Remote() && db.Proxy != nil && db.Proxy.Local != nil {
			return name
		}
	}

	return ""
}

// entryOf returns the key and the value of an entry of a mapping node,
// or nil.
func entryOf(node *yaml.Node, key string) (*yaml.Node, *yaml.Node) {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil, nil
	}

	for index := 0; index+1 < len(node.Content); index += 2 {
		if node.Content[index].Value == key {
			return node.Content[index], node.Content[index+1]
		}
	}

	return nil, nil
}

// child returns the value of a key of a mapping node, or nil.
func child(node *yaml.Node, key string) *yaml.Node {
	_, value := entryOf(node, key)

	return value
}

// listRemovals completes the removals of moved, entries of the list or
// mapping under key that has total entries. An entry of a collection that
// is written on the lines of other entries, in the flow style, is one
// that only a person can remove. When every entry goes, the key goes too,
// as empty names what that leaves.
func listRemovals(
	file string,
	key, collection *yaml.Node,
	total int,
	moved []ComposeRemoval,
	empty string,
	last int,
	inline bool,
) []ComposeRemoval {
	if len(moved) == 0 {
		return nil
	}

	flow := collection.Style&yaml.FlowStyle != 0
	end := lastLine(collection, last)

	switch {
	case inline:
		// The mapping that holds key is written on lines of its own
		// entries.
		for index := range moved {
			moved[index].Manual = true
		}

		return moved
	case len(moved) < total:
		for index := range moved {
			moved[index].Manual = flow
		}

		return moved
	case flow && end != key.Line:
		// The closing bracket may be on a line of its own.
		for index := range moved {
			moved[index].Manual = true
		}

		return moved
	}

	return append(moved, ComposeRemoval{File: file, Line: key.Line, Last: key.Line, What: empty})
}

// keys are the keys of a mapping node, in the order of the file.
func keys(node *yaml.Node) []string {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}

	names := make([]string, 0, len(node.Content)/2)

	for index := 0; index+1 < len(node.Content); index += 2 {
		names = append(names, node.Content[index].Value)
	}

	return names
}

// secretOf returns the top-level secret that an entry of the secrets of a
// service names, and its file name under /run/secrets, or "" for a target
// elsewhere.
func secretOf(item *yaml.Node) (source, target string) {
	if item.Kind == yaml.ScalarNode {
		return item.Value, item.Value
	}

	from := child(item, "source")
	to := child(item, "target")

	if from == nil {
		return "", ""
	}

	switch {
	case to == nil:
		return from.Value, from.Value
	case !strings.Contains(to.Value, "/"):
		return from.Value, to.Value
	case path.Dir(path.Clean(to.Value)) == compose.SecretsDirectory:
		return from.Value, path.Base(to.Value)
	}

	return from.Value, ""
}

// publishedPort returns the port that an entry of the ports of a service
// publishes on this computer, as the file writes it, or "".
func publishedPort(item *yaml.Node) string {
	if item.Kind == yaml.MappingNode {
		if published := child(item, "published"); published != nil {
			return compose.PortValue(published.Value)
		}

		return ""
	}

	parts := compose.PortParts(item.Value)

	if len(parts) < 2 {
		return ""
	}

	return compose.PortValue(parts[len(parts)-2])
}

// lastLine returns the last line that node has content on, at most limit.
func lastLine(node *yaml.Node, limit int) int {
	line := node.Line

	for _, part := range node.Content {
		line = max(line, lastLine(part, limit))
	}

	return min(line, limit)
}

// expandVariables replaces the ${NAME} and $NAME references of text that
// variables has, and leaves the others.
func expandVariables(text string, variables map[string]string) string {
	return os.Expand(text, func(name string) string {
		name, _, _ = strings.Cut(name, ":")
		name, _, _ = strings.Cut(name, "-")

		if value, found := variables[name]; found {
			return value
		}

		return "${" + name + "}"
	})
}

// YAML returns the compose.services section of the suggestion.
func (suggestion ComposeSuggestion) YAML() (string, error) {
	type service struct {
		SecretFiles       map[string]string `yaml:"secretFiles,omitempty"`
		SecretRefs        map[string]string `yaml:"secretRefs,omitempty"`
		Database          string            `yaml:"database,omitempty"`
		DatabaseVariables *bool             `yaml:"databaseVariables,omitempty"`
	}

	services := map[string]service{}

	for name, entry := range suggestion.Services {
		services[name] = service(entry)
	}

	var out strings.Builder

	encoder := yaml.NewEncoder(&out)
	encoder.SetIndent(2)

	err := encoder.Encode(map[string]any{"compose": map[string]any{"services": services}})

	if err == nil {
		err = encoder.Close()
	}

	return out.String(), err
}
