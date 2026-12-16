package project

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"

	"go.yaml.in/yaml/v3"

	"github.com/TaitoUnited/taito-go/internal/extension"
	"github.com/TaitoUnited/taito-go/internal/extension/remote"
)

type pluginManifest struct {
	Version int             `yaml:"version"`
	Name    string          `yaml:"name"`
	Tasks   map[string]Task `yaml:"tasks"`
	// settings are declared by version 2 manifests.
	settings map[string]extension.Setting
}

// PluginEntry is an item of `plugins` in taito.yaml: the path of a plugin
// manifest, or a mapping with the path, the settings of the plugin and the
// environments that it is limited to.
type PluginEntry struct {
	// Path is the manifest (taito-plugin.yaml) relative to the project
	// root, or a pinned remote source:
	// `git+https://HOST/ORG/REPO.git#REF[:SUBDIR]`,
	// `git+ssh://USER@HOST/ORG/REPO.git#REF[:SUBDIR]` or
	// `https://HOST/PATH.tar.gz#sha256=HEX[:SUBDIR]`. An entry can be just
	// the path.
	Path string `yaml:"path" schema:"required,short"`
	// Settings gives values to the settings that the manifest declares.
	Settings map[string]any `yaml:"settings" schema:"keys=settingName"`
	// Environments limits the plugin to these environments, which
	// environments defines; local, the environment of a command without
	// `--env`, needs no entry there. A pattern of environments, such as
	// `pr-*`, stands for the environments that it matches.
	Environments []string `yaml:"environments" schema:"items=environment"`

	// node locates the entry and settings its settings in taito.yaml.
	node, settings *yaml.Node
}

// UnmarshalYAML accepts a path or a mapping.
func (entry *PluginEntry) UnmarshalYAML(node *yaml.Node) error {
	switch node.Kind {
	case yaml.ScalarNode:
		if err := node.Decode(&entry.Path); err != nil {
			return err
		}
	case yaml.MappingNode:
		type plain PluginEntry

		if err := node.Decode((*plain)(entry)); err != nil {
			return err
		}

		if index := keyIndex(node, "settings"); index >= 0 {
			entry.settings = node.Content[index+1]
		}
	default:
		return positioned(
			node,
			errors.New(
				"a plugin is a manifest path or a mapping with path, settings and environments",
			),
		)
	}

	entry.node = node

	return nil
}

// pluginOverride is a plugin of environments.ENV.plugins, by plugin name.
type pluginOverride struct {
	// Settings overrides settings of the plugin for the environment.
	Settings map[string]any `yaml:"settings" schema:"keys=settingName"`
}

// Plugin is a plugin of taito.yaml that applies to a resolved environment.
type Plugin struct {
	Name string
	// Manifest is the path of the manifest.
	Manifest string
	// Settings holds the values for the environment, defaults included.
	Settings map[string]any
}

// projectPlugin is a plugin of taito.yaml and what its manifest declares.
type projectPlugin struct {
	PluginEntry
	name, manifest string
	declared       map[string]extension.Setting
}

// pluginTask is a task from a plugin manifest, the manifest's path, the
// plugin's name and the environments that the plugin is limited to.
type pluginTask struct {
	Task
	manifest, plugin string
	environments     []string
}

// applies reports whether the plugin of the task applies to environment.
func (task pluginTask) applies(environment string) bool {
	return extension.Condition{Environments: task.environments}.Applies(environment)
}

// DisabledTask is a task of a plugin that does not apply to an environment.
type DisabledTask struct {
	Plugin string
	// Environments are those that the plugin is limited to.
	Environments []string
}

// loadPlugins reads the manifests of the plugins, relative to the project
// file. Secret references and name conflicts with project tasks depend on
// the environment and are checked when one is resolved.
func (file *File) loadPlugins(entries []PluginEntry) error {
	file.tasks = make(map[string]pluginTask)
	names := make(map[string]string)
	environments := file.keys()

	for _, entry := range entries {
		src := source{path: file.Path, origins: file.origins, parts: file.partNodes}
		origin, err := remote.Parse(entry.Path)

		if err != nil {
			return src.report(positioned(entry.node, err))
		}

		if !origin.Remote() && !localPath(entry.Path) {
			return src.report(
				positioned(
					entry.node,
					fmt.Errorf("plugin path %q must be relative to the project root", entry.Path),
				),
			)
		}

		// local needs no entry under environments.
		for _, name := range entry.Environments {
			if name != LocalEnvironment && !slices.Contains(environments, name) {
				return src.report(
					positioned(
						entry.node,
						fmt.Errorf(
							"plugin %s: environment %q is not defined%s",
							entry.Path,
							name,
							suggestion(name, environments),
						),
					),
				)
			}
		}

		path := filepath.Join(filepath.Dir(file.Path), entry.Path)

		if origin.Remote() {
			path, err = file.locate(origin)

			if errors.Is(err, remote.ErrNotFetched) {
				file.unfetched = append(file.unfetched, origin)
				continue
			}

			if err != nil {
				return src.report(positioned(entry.node, err))
			}
		}

		plugin, err := readPlugin(path)

		if err != nil {
			return err
		}

		if previous, found := names[plugin.Name]; found {
			return fmt.Errorf(
				"%s: plugin %q is already registered by %s",
				path,
				plugin.Name,
				previous,
			)
		}

		names[plugin.Name] = path
		file.plugins = append(
			file.plugins,
			projectPlugin{entry, plugin.Name, path, plugin.settings},
		)

		for _, name := range slices.Sorted(maps.Keys(plugin.Tasks)) {
			qualified := plugin.Name + "." + name

			if previous, found := file.tasks[qualified]; found {
				return fmt.Errorf(
					"%s: plugin task %q is already registered by %s",
					path,
					qualified,
					previous.manifest,
				)
			}

			file.tasks[qualified] = pluginTask{
				plugin.Tasks[name],
				path,
				plugin.Name,
				entry.Environments,
			}
		}
	}

	return file.checkOverrides(slices.Sorted(maps.Keys(names)))
}

// locate returns the manifest of a remote plugin.
func (file *File) locate(origin remote.Source) (string, error) {
	if file.options.Plugins != nil {
		return file.options.Plugins(origin)
	}

	return remote.NewCache(nil).Manifest(context.Background(), origin, false)
}

// Unfetched lists the remote plugins that were left out because the cache
// does not have them.
func (file File) Unfetched() []remote.Source { return slices.Clone(file.unfetched) }

// PluginSources reads the sources of the plugins of the configuration at
// path, without loading their manifests, so that they can be fetched.
func PluginSources(path string) ([]remote.Source, error) {
	data, err := os.ReadFile(path)

	if err != nil {
		return nil, fmt.Errorf("open configuration: %w", err)
	}

	document, err := readDocument(bytes.NewReader(data))

	if err != nil {
		return nil, source{path: path}.report(err)
	}

	src := source{path: path, root: document}
	index := -1

	if document.Kind == yaml.MappingNode {
		index = keyIndex(document, "plugins")
	}

	if index < 0 {
		return nil, nil
	}

	var entries []PluginEntry

	if err := document.Content[index+1].Decode(&entries); err != nil {
		return nil, src.report(err)
	}

	var sources []remote.Source

	for _, entry := range entries {
		origin, err := remote.Parse(entry.Path)

		if err != nil {
			return nil, src.report(positioned(entry.node, err))
		}

		sources = append(sources, origin)
	}

	return sources, nil
}

// checkOverrides checks that environments override the settings of known
// plugins. The names of plugins that are not fetched are unknown.
func (file *File) checkOverrides(plugins []string) error {
	if len(file.unfetched) > 0 {
		return nil
	}

	var problems []error

	for _, environment := range file.keys() {
		overlay := file.pluginOverlays[environment]

		for index := 0; overlay != nil && index+1 < len(overlay.Content); index += 2 {
			if key := overlay.Content[index]; !slices.Contains(plugins, key.Value) {
				problems = append(
					problems,
					positioned(
						key,
						fmt.Errorf("environment %q: plugins.%s: no plugin %q in plugins%s",
							environment, key.Value, key.Value, suggestion(key.Value, plugins)),
					),
				)
			}
		}
	}

	return source{
		path:    file.Path,
		origins: file.origins,
		parts:   file.partNodes,
	}.report(
		errors.Join(problems...),
	)
}

// resolvePlugins returns the plugins that apply to environment, with the
// settings of the entries of chain, the environments section entries of
// the environment, merged onto those of the entry. vars are what the
// variables of the settings of the entry stand for.
func (file File) resolvePlugins(
	environment string,
	chain []string,
	vars environmentName,
	variables map[string]string,
) ([]Plugin, error) {
	var resolved []Plugin
	var problems []error

	for _, plugin := range file.plugins {
		if !(extension.Condition{Environments: plugin.Environments}).Applies(environment) {
			continue
		}

		node, errs := vars.substitute(plugin.settings)
		problems = append(problems, errs...)

		for _, entry := range chain {
			if override := file.settingsOverride(entry, plugin.name); override != nil {
				override, errs = file.variables(environment, entry).substitute(override)
				node = merge(node, override)

				problems = append(problems, errs...)
			}
		}

		// The settings of plugins read the variables of the environment,
		// like the other settings.
		node, errs = substituteValues(node, variables)
		problems = append(problems, errs...)

		settings, err := plugin.resolveSettings(node, environment)

		if err != nil {
			for _, problem := range flatten(err) {
				problems = append(problems, fmt.Errorf("plugin %s: %w", plugin.name, problem))
			}
		}

		resolved = append(
			resolved,
			Plugin{Name: plugin.name, Manifest: plugin.manifest, Settings: settings},
		)
	}

	return resolved, errors.Join(problems...)
}

// checkPluginOverrides checks that each plugin of environments.ENV.plugins
// and its settings are mappings or null. Merged onto the settings of the
// entry, any other value would replace them all.
func checkPluginOverrides(environment string, plugins *yaml.Node) []error {
	var problems []error

	for index := 0; plugins != nil && index+1 < len(plugins.Content); index += 2 {
		name, override := plugins.Content[index].Value, dereference(plugins.Content[index+1])

		if !isNull(override) && override.Kind != yaml.MappingNode {
			problems = append(
				problems,
				positioned(
					override,
					fmt.Errorf(
						"environment %q: plugins.%s must be a mapping with settings",
						environment,
						name,
					),
				),
			)

			continue
		}

		if index := keyIndex(override, "settings"); index >= 0 {
			if settings := dereference(
				override.Content[index+1],
			); !isNull(settings) &&
				settings.Kind != yaml.MappingNode {
				problems = append(
					problems,
					positioned(
						settings,
						fmt.Errorf(
							"environment %q: plugins.%s.settings must map setting names to values",
							environment,
							name,
						),
					),
				)
			}
		}
	}

	return problems
}

// settingsOverride returns environments.ENV.plugins.NAME.settings, or nil
// when the environment does not override them; a null overrides nothing.
func (file File) settingsOverride(environment, name string) *yaml.Node {
	overlay := file.pluginOverlays[environment]

	for _, key := range []string{name, "settings"} {
		if overlay == nil || overlay.Kind != yaml.MappingNode || keyIndex(overlay, key) < 0 {
			return nil
		}

		overlay = dereference(overlay.Content[keyIndex(overlay, key)+1])
	}

	if overlay == nil || overlay.Kind != yaml.MappingNode {
		return nil
	}

	return overlay
}

// resolveSettings checks the settings of a plugin against its manifest and
// adds the defaults.
func (plugin projectPlugin) resolveSettings(
	node *yaml.Node,
	environment string,
) (map[string]any, error) {
	settings := map[string]any{}
	names := slices.Sorted(maps.Keys(plugin.declared))
	node = dereference(node)

	var problems []error

	for index := 0; node != nil && node.Kind == yaml.MappingNode && index+1 < len(node.Content); index += 2 {
		key, value := node.Content[index], node.Content[index+1]
		setting, found := plugin.declared[key.Value]

		if !found {
			problems = append(
				problems,
				positioned(
					key,
					fmt.Errorf("unknown setting %q%s", key.Value, suggestion(key.Value, names)),
				),
			)

			continue
		}

		var decoded any

		err := value.Decode(&decoded)

		if err == nil {
			settings[key.Value], err = setting.Convert(decoded)
		}

		if err != nil {
			problems = append(
				problems,
				positioned(value, fmt.Errorf("setting %s: %w", key.Value, err)),
			)
		}
	}

	for _, name := range names {
		setting := plugin.declared[name]

		if _, set := settings[name]; set {
			continue
		}

		switch {
		case setting.Default != nil:
			settings[name], _ = setting.Convert(setting.Default)
		case setting.Required && environment == "":
			problems = append(problems, positioned(plugin.node, fmt.Errorf(
				"set required setting %q; limit the plugin with environments to set it per environment only",
				name,
			)))
		case setting.Required:
			problems = append(
				problems,
				positioned(plugin.node, fmt.Errorf("set required setting %q", name)),
			)
		}
	}

	return settings, errors.Join(problems...)
}

// suggestion is a "did you mean" hint for the candidate closest to name.
func suggestion(name string, candidates []string) string {
	if best := extension.Suggest(name, candidates); best != "" {
		return fmt.Sprintf("; did you mean %q?", best)
	}

	return ""
}

// readPlugin reads and validates a plugin manifest. Problems are located in
// the manifest like those of taito.yaml.
func readPlugin(path string) (pluginManifest, error) {
	data, err := os.ReadFile(path)

	if err != nil {
		return pluginManifest{}, err
	}

	document, err := readDocument(bytes.NewReader(data))

	if err != nil {
		return pluginManifest{}, source{path: path}.report(err)
	}

	src := source{path: path, root: document}

	var settings map[string]extension.Setting

	if document.Kind != yaml.MappingNode {
		return pluginManifest{}, src.report(
			positioned(document, errors.New("the plugin manifest must be a mapping")),
		)
	}

	if index := keyIndex(
		document,
		"version",
	); index >= 0 &&
		document.Content[index+1].Value == "2" {
		// The extension package validates what version 2 adds; tasks are
		// checked here with the rest of the configuration.
		manifest, err := extension.ParseManifest(data)

		if err != nil {
			return pluginManifest{}, src.report(err)
		}

		document = onlyKeys(document, "version", "name", "tasks")
		settings = manifest.Settings
	}

	if err := errors.Join(checkFields(document, reflect.TypeFor[pluginManifest]())...); err != nil {
		return pluginManifest{}, src.report(err)
	}

	var plugin pluginManifest

	if err := document.Decode(&plugin); err != nil {
		return pluginManifest{}, src.report(err)
	}

	if plugin.Version != 1 && plugin.Version != 2 {
		return pluginManifest{}, src.report(
			entry(errors.New("set plugin version to 1 or 2"), "version"),
		)
	}

	if !ValidName(plugin.Name) {
		return pluginManifest{}, src.report(
			entry(fmt.Errorf("invalid plugin name %q", plugin.Name), "name"),
		)
	}

	if err := validateTasks(plugin.Tasks); err != nil {
		return pluginManifest{}, src.report(err)
	}

	plugin.settings = settings

	return plugin, nil
}

// onlyKeys returns a copy of a mapping node with only keys.
func onlyKeys(node *yaml.Node, keys ...string) *yaml.Node {
	filtered := *node
	filtered.Content = nil

	for index := 0; index+1 < len(node.Content); index += 2 {
		if slices.Contains(keys, node.Content[index].Value) {
			filtered.Content = append(filtered.Content, node.Content[index], node.Content[index+1])
		}
	}

	return &filtered
}
