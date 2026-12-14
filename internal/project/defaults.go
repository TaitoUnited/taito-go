package project

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/TaitoUnited/taito-go/internal/extension/remote"
)

// The files that add settings to taito.yaml, besides the project file.
const (
	// UserDefaultsName is the file in ~/.taito with the defaults of a
	// developer for every project.
	UserDefaultsName = "defaults.yaml"
	// UserOverridesName is the file next to taito.yaml with a developer's
	// own settings for the local environment of one project.
	UserOverridesName = "taito.user.yaml"
)

// The kinds of Layer, from the lowest precedence to the highest.
const (
	LayerUser         = "user"
	LayerOrganization = "organization"
	LayerProject      = "project"
	LayerOverrides    = "overrides"
	// layerAlone is a defaults file that is checked outside a project.
	layerAlone = "defaults"
)

// DefaultsSettings is the defaults section of taito.yaml: which files add
// defaults to the base settings of the project.
type DefaultsSettings struct {
	// Organization names the defaults file that the projects of an
	// organization share: a path relative to the project root, or a remote
	// source pinned like a remote plugin that names the file itself after
	// its colon, such as
	// `git+https://github.com/acme/taito-defaults.git#v3:defaults.yaml`. It
	// is merged under the base settings of taito.yaml, and read in CI/CD
	// too.
	Organization string `yaml:"organization"`
	// User reads the developer's own files: ~/.taito/defaults.yaml under the
	// organization defaults, and taito.user.yaml of the project over the
	// local environment. false makes the configuration the same for every
	// developer. Neither file is read in CI/CD.
	User *bool `yaml:"user" default:"true"`
}

// userFiles reports whether the developer's own files apply.
func (settings *DefaultsSettings) userFiles() bool {
	return settings == nil || settings.User == nil || *settings.User
}

// Layer is a file whose settings make up the configuration.
type Layer struct {
	// Kind is LayerUser, LayerOrganization, LayerProject or
	// LayerOverrides.
	Kind string `json:"kind"`
	// Path is the file that was read.
	Path string `json:"path"`
	// Source is the organization defaults as taito.yaml names them, when
	// that is a remote source.
	Source string `json:"source,omitempty"`
}

// Description names the kind of layer for messages, such as "user
// defaults".
func (layer Layer) Description() string {
	switch layer.Kind {
	case LayerUser:
		return "user defaults"
	case LayerOrganization:
		return "organization defaults"
	case LayerOverrides:
		return "overrides of local"
	case layerAlone:
		return "defaults file"
	}

	return "project"
}

// layerOnly lists the keys that a defaults or overrides file cannot set:
// what makes the project what it is, and what enables the compatibility
// runtime. Overrides cannot replace the plugins either, which every
// environment shares, and the user defaults cannot set them, as their
// hooks and steps would run on one computer only.
var layerOnly = []string{"name", "defaults", "environments", "zone", "legacy"}

// readLayer reads a defaults or overrides file into the node of its
// settings, without version. Every node of the file is recorded in origins
// with its path, so that problems found after the merge name the file.
func readLayer(path, kind string, origins map[*yaml.Node]string) (*yaml.Node, error) {
	data, err := os.ReadFile(path)

	if err != nil {
		return nil, fmt.Errorf("read the %s: %w", Layer{Kind: kind}.Description(), err)
	}

	document, err := readDocument(bytes.NewReader(data))

	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}

	src := source{path: path}

	if document.Kind != yaml.MappingNode {
		return nil, src.report(
			positioned(document, errors.New("the file must be a mapping of taito.yaml settings")),
		)
	}

	var problems []error

	forbidden := layerOnly

	// The overrides of local may change the variables that the Compose
	// commands and the 1.x commands get, as taito-user-config.sh did, but
	// not enable the compatibility runtime.
	if kind == LayerOverrides {
		forbidden = append(
			slices.DeleteFunc(
				slices.Clone(layerOnly),
				func(key string) bool { return key == "legacy" },
			),
			"plugins",
		)

		if index := keyIndex(document, "legacy"); index >= 0 {
			legacy := dereference(document.Content[index+1])

			for field := 0; legacy.Kind == yaml.MappingNode && field+1 < len(legacy.Content); field += 2 {
				if key := legacy.Content[field]; key.Value != "variables" {
					problems = append(
						problems,
						positioned(
							key,
							fmt.Errorf("legacy.%s cannot be set in %s; only legacy.variables can",
								key.Value, UserOverridesName),
						),
					)
				}
			}
		}
	}

	settings := &yaml.Node{
		Kind:   yaml.MappingNode,
		Tag:    document.Tag,
		Line:   document.Line,
		Column: document.Column,
	}
	version := false

	for index := 0; index+1 < len(document.Content); index += 2 {
		key, value := document.Content[index], document.Content[index+1]

		switch {
		case key.Value == "version":
			version = true

			if value.Kind != yaml.ScalarNode || value.Value != "1" {
				problems = append(problems, positioned(value, errors.New("set version to 1")))
			}
		case kind == LayerUser && key.Value == "plugins":
			// The user defaults are not read in CI/CD, and their hooks and
			// steps would change what deploy does on one computer only.
			problems = append(
				problems,
				positioned(
					key,
					fmt.Errorf(
						"plugins cannot be set in the user defaults, which CI/CD does not read; "+
							"list the plugin in %s or in the organization defaults",
						ConfigName,
					),
				),
			)
		case slices.Contains(forbidden, key.Value):
			problems = append(
				problems,
				positioned(key, fmt.Errorf("%s cannot be set in the %s; set it in %s", key.Value,
					Layer{Kind: kind}.Description(), ConfigName)),
			)
		default:
			settings.Content = append(settings.Content, key, value)
		}
	}

	if !version {
		problems = append(
			problems,
			positioned(document, errors.New("set version: 1 at the top of the file")),
		)
	}

	if err := errors.Join(problems...); err != nil {
		return nil, src.report(err)
	}

	record(settings, path, origins)

	return settings, nil
}

// record adds node and every node under it to origins with path.
func record(node *yaml.Node, path string, origins map[*yaml.Node]string) {
	if node == nil {
		return
	}

	origins[node] = path

	for _, child := range node.Content {
		record(child, path, origins)
	}

	if node.Alias != nil {
		record(node.Alias, path, origins)
	}
}

// loadLayers reads the defaults that taito.yaml and options select, in
// the order of precedence, and merges them under root, the base settings
// of the project. It sets file.layers, file.origins and file.overrides.
func (file *File) loadLayers(
	root *yaml.Node,
	settings *DefaultsSettings,
	settingsNode *yaml.Node,
) (*yaml.Node, error) {
	file.origins = map[*yaml.Node]string{}
	file.layerNodes = map[string]*yaml.Node{}

	var merged *yaml.Node

	userFiles := settings.userFiles()

	if path := file.options.UserDefaults; path != "" && userFiles {
		if _, err := os.Stat(path); err == nil || file.options.RequireUserDefaults {
			node, err := readLayer(path, LayerUser, file.origins)

			if err != nil {
				return nil, err
			}

			merged = node

			file.layers = append(file.layers, Layer{Kind: LayerUser, Path: path})
			file.layerNodes[path] = node
		}
	}

	if settings != nil && settings.Organization != "" {
		layer, err := file.organizationLayer(settings.Organization, settingsNode)

		if err != nil {
			return nil, err
		}

		node, err := readLayer(layer.Path, LayerOrganization, file.origins)

		if err != nil {
			return nil, err
		}

		merged = merge(merged, node)

		file.layers = append(file.layers, layer)
		file.layerNodes[layer.Path] = node
	}

	file.layers = append(file.layers, Layer{Kind: LayerProject, Path: file.Path})

	if file.options.UserOverrides && userFiles {
		path := filepath.Join(filepath.Dir(file.Path), UserOverridesName)

		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			node, err := readLayer(path, LayerOverrides, file.origins)

			if err != nil {
				return nil, err
			}

			file.overrides = node
			file.layers = append(file.layers, Layer{Kind: LayerOverrides, Path: path})
			file.layerNodes[path] = node
		}
	}

	if merged == nil {
		return root, nil
	}

	return merge(merged, root), nil
}

// organizationLayer finds the organization defaults that taito.yaml names:
// a file of the project, or a file of a remote source, which is fetched
// into the cache of remote plugins when needed.
func (file *File) organizationLayer(name string, node *yaml.Node) (Layer, error) {
	src := source{path: file.Path}
	at := func(err error) error {
		if key, _ := walk(node, []string{"organization"}); key != nil {
			return src.report(positioned(key, err))
		}

		return src.report(err)
	}

	origin, err := remote.Parse(name)

	if err != nil {
		return Layer{}, at(fmt.Errorf("defaults.organization: %w", err))
	}

	if !origin.Remote() {
		if !localPath(name) {
			return Layer{}, at(
				fmt.Errorf(
					"defaults.organization %q must be a path relative to the project root, or a remote source",
					name,
				),
			)
		}

		return Layer{
			Kind: LayerOrganization,
			Path: filepath.Join(filepath.Dir(file.Path), name),
		}, nil
	}

	if origin.Subdir == "" ||
		!strings.HasSuffix(origin.Subdir, ".yaml") && !strings.HasSuffix(origin.Subdir, ".yml") {
		return Layer{}, at(
			fmt.Errorf(
				"defaults.organization %q must name the defaults file after its colon, such as %s#v1:defaults.yaml",
				name,
				strings.SplitN(name, "#", 2)[0],
			),
		)
	}

	locate := file.options.Defaults

	if locate == nil {
		locate = file.options.Plugins
	}

	if locate == nil {
		return Layer{}, at(fmt.Errorf("defaults.organization %s is not fetched", name))
	}

	path, err := locate(origin)

	if err != nil {
		return Layer{}, at(fmt.Errorf("defaults.organization: %w", err))
	}

	return Layer{Kind: LayerOrganization, Path: path, Source: name}, nil
}

// ValidateDefaults checks a defaults file alone, outside a project: that
// it is a mapping of taito.yaml settings with version 1, has only the keys
// that a defaults file may set, with values of the right types, and uses
// variables correctly. What depends on the project, such as a secret that
// a task refers to, is checked when a project merges the file.
func ValidateDefaults(path string) error {
	origins := map[*yaml.Node]string{}
	node, err := readLayer(path, layerAlone, origins)

	if err != nil {
		return err
	}

	src := source{path: path, root: node}
	substituted, problems := environmentName{
		name:    LocalEnvironment,
		project: "project",
	}.substitute(
		node,
	)

	if err := errors.Join(problems...); err != nil {
		return src.report(err)
	}

	if err := errors.Join(checkFields(substituted, reflect.TypeFor[config]())...); err != nil {
		return src.report(err)
	}

	substituted, _, problems = applySecretDefaults(substituted)

	if err := errors.Join(problems...); err != nil {
		return src.report(err)
	}

	var data config

	if err := substituted.Decode(&data); err != nil {
		return src.report(err)
	}

	return nil
}

// checkLocalLayers reports a remote database or secret of local, whose
// resolved configuration is data, that only the defaults or the overrides
// make remote: they never make local reach another computer. projectOnly
// is local as taito.yaml alone resolves it.
func (file File) checkLocalLayers(data, projectOnly config) error {
	var problems []error

	for _, alias := range slices.Sorted(maps.Keys(data.Databases)) {
		db := data.Databases[alias]
		own, found := projectOnly.Databases[alias]

		if !db.Remote() || found && own.Remote() {
			continue
		}

		reach := db.RemoteProxy()

		if reach == "" {
			reach = "host " + db.Host
		}

		problems = append(
			problems,
			file.layerProblem(
				[]string{"databases", alias},
				fmt.Sprintf("database %q of local is remote (%s)", alias, reach),
			),
		)
	}

	for _, alias := range slices.Sorted(maps.Keys(data.Secrets)) {
		ref := data.Secrets[alias]
		own, found := projectOnly.Secrets[alias]

		if ref.RemoteStore() == "" || found && own.RemoteStore() != "" {
			continue
		}

		// The setting of a defaults file that made the secret remote.
		path := []string{"secrets", alias}

		switch store := secretStoreOf(ref); {
		case slices.Contains(ref.FromDefaults, "store") && file.layerSets("secretDefaults", "store"):
			path = []string{"secretDefaults", "store"}
		case slices.ContainsFunc(ref.FromDefaults, func(taken string) bool {
			return strings.HasPrefix(taken, store+".")
		}) && !file.layerSets(path...):
			path = []string{"secretDefaults", store}
		}

		problems = append(
			problems,
			file.layerProblem(
				path,
				fmt.Sprintf("secret %q of local is in %s", alias, ref.RemoteStore()),
			),
		)
	}

	return errors.Join(problems...)
}

// layerProblem reports that the defaults or overrides that set path make
// local remote, as problem describes.
func (file File) layerProblem(path []string, problem string) error {
	err := fmt.Errorf(
		"%s, which the %s set; defaults and %s never make local reach another computer: "+
			"set %s for local in %s, or use --env with an environment that has it",
		problem,
		file.layerOf(path),
		UserOverridesName,
		strings.Join(path, "."),
		ConfigName,
	)

	// The entry of the file with the highest precedence that sets it.
	for _, layer := range slices.Backward(file.layers) {
		if key, complete := walk(
			file.layerNodes[layer.Path],
			path,
		); layer.Kind != LayerProject && complete &&
			key != nil {
			return positioned(key, err)
		}
	}

	return err
}

// layerSets tells whether a defaults or overrides file sets path.
func (file File) layerSets(path ...string) bool {
	for _, layer := range file.layers {
		if key, complete := walk(file.layerNodes[layer.Path], path); layer.Kind != LayerProject &&
			complete && key != nil {
			return true
		}
	}

	return false
}

// layerOf describes the defaults or overrides files that set path.
func (file File) layerOf(path []string) string {
	var names []string

	for _, layer := range file.layers {
		if key, complete := walk(
			file.layerNodes[layer.Path],
			path,
		); layer.Kind != LayerProject && complete &&
			key != nil {
			names = append(names, layer.Description())
		}
	}

	if len(names) == 0 {
		return "defaults"
	}

	return strings.Join(names, " and ")
}

// projectOnly decodes environment name, whose overrides are chain, as
// taito.yaml alone resolves it, without the defaults and overrides files,
// and without validating it; a configuration that does not decode
// without them is empty.
func (file File) projectOnly(name string, chain []string) config {
	node, _ := file.vars(name).substitute(file.projectRoot)

	for _, entry := range chain {
		overlay, _ := file.variables(name, entry).substitute(file.environments[entry])
		node = merge(node, overlay)
	}

	node, _, _ = expandVariables(node)
	node, from, _ := applySecretDefaults(node)

	var data config

	if err := node.Decode(&data); err != nil {
		return config{}
	}

	data.markSecretDefaults(from)

	return data
}

// layersOf lists the files that make up environment name: the overrides
// apply to local only.
func (file File) layersOf(name string) []Layer {
	return slices.DeleteFunc(slices.Clone(file.layers), func(layer Layer) bool {
		return layer.Kind == LayerOverrides && name != LocalEnvironment
	})
}

// Layers lists the files that make up the configuration, from the lowest
// precedence to the highest: the user defaults, the organization defaults,
// taito.yaml and the overrides of local, those that were read.
func (file File) Layers() []Layer {
	return slices.Clone(file.layers)
}

// Name is the name of the project, the name setting of taito.yaml.
func (file File) Name() string {
	return file.name
}

// origins lists the settings of node, a resolved configuration, that a
// defaults or overrides file set, by their dotted path, with the file.
func (file File) originsOf(node *yaml.Node) map[string]string {
	if len(file.origins) == 0 {
		return nil
	}

	found := map[string]string{}

	var visit func(*yaml.Node, []string)

	visit = func(node *yaml.Node, path []string) {
		node = dereference(node)

		if node == nil || node.Kind != yaml.MappingNode {
			return
		}

		for index := 0; index+1 < len(node.Content); index += 2 {
			key, value := node.Content[index], dereference(node.Content[index+1])
			keyPath := append(slices.Clone(path), key.Value)

			if value != nil && value.Kind == yaml.MappingNode && len(value.Content) > 0 {
				visit(value, keyPath)
				continue
			}

			if origin, set := file.origins[key]; set {
				found[strings.Join(keyPath, ".")] = origin
			}
		}
	}

	visit(node, nil)

	if len(found) == 0 {
		return nil
	}

	return found
}
