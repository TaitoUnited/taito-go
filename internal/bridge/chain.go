package bridge

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/extension"
	"github.com/TaitoUnited/taito-go/internal/workflow"
)

type chainPlan struct {
	plugins []string
	before  []string
	command []string
	after   []string
	// entries holds the planned steps of every stage.
	entries []planEntry
}

// full returns the chain of every stage. The chain variables separate the
// entries with newlines, so an entry cannot contain one.
func (plan chainPlan) full() ([]string, error) {
	full := slices.Concat(plan.before, plan.command, plan.after)

	for _, entry := range full {
		if strings.ContainsRune(entry, '\n') {
			return nil, fmt.Errorf("plugin path cannot contain a newline: %q", entry)
		}
	}

	return full, nil
}

// discoverChain plans the chain of command. The last root is the built-in
// plugin directory, whose plugins can also have steps implemented in Go.
// Go steps appear in the chain by reference, handler files by path.
// manifests are the plugins of taito.yaml that apply to environment.
func discoverChain(
	command, environment string,
	plugins, roots, manifests []string,
) (chainPlan, error) {
	var plan chainPlan

	enabled, err := enabledPlugins(environment, plugins, roots)

	if err != nil {
		return chainPlan{}, err
	}

	enabled = withProjectPlugins(enabled, manifests)

	stages, err := workflowStages(command, enabled)

	if err != nil {
		return chainPlan{}, err
	}

	// Version 2 extensions are placed by name, after the built-in order is
	// known.
	for _, plugin := range enabled {
		if plugin.file == "" {
			plan.plugins = append(plan.plugins, plugin.name)
		}

		manifest, err := plugin.manifest()

		if err != nil {
			return chainPlan{}, err
		}

		if problem := missingSettings(plugin, manifest, manifests); problem != "" {
			return chainPlan{}, fmt.Errorf("%s: %s", manifest.Path, problem)
		}

		if manifest != nil {
			if err := placeExtension(&stages, command, manifest); err != nil {
				return chainPlan{}, err
			}
		}
	}

	for _, stage := range stages {
		plan.entries = append(plan.entries, stage...)
	}

	plan.before = workflow.Refs(stages[workflow.Before.Rank()])
	plan.command = workflow.Refs(stages[workflow.Main.Rank()])
	plan.after = workflow.Refs(stages[workflow.After.Rank()])

	return plan, nil
}

// enabledPlugin is a plugin of the chain and its directory, empty when no
// root has it.
type enabledPlugin struct {
	name, directory string
	// builtin plugins can have Go steps; the others can have a version 2
	// manifest.
	builtin bool
	// file is the manifest of a plugin of taito.yaml, which has no
	// directory of handler files.
	file string
}

// manifestFile is the path of the manifest that an extension plugin can
// have.
func (plugin enabledPlugin) manifestFile() string {
	if plugin.file != "" || plugin.directory == "" || plugin.builtin {
		return plugin.file
	}

	return filepath.Join(plugin.directory, extension.ManifestName)
}

// manifest returns the version 2 manifest of an extension plugin, or nil.
func (plugin enabledPlugin) manifest() (*extension.Manifest, error) {
	if plugin.manifestFile() == "" {
		return nil, nil
	}

	return pluginManifest(plugin.manifestFile())
}

// missingSettings describes the problem of an extension that taito_plugins
// or taito_extensions enables, and not plugins: of taito.yaml as well,
// although it requires settings, which only taito.yaml can give. It returns
// an empty string for other plugins.
func missingSettings(
	plugin enabledPlugin,
	manifest *extension.Manifest,
	manifests []string,
) string {
	if plugin.file != "" || manifest == nil || slices.Contains(manifests, manifest.Path) {
		return ""
	}

	required := manifest.RequiredSettings()

	if len(required) == 0 {
		return ""
	}

	return fmt.Sprintf("extension %s requires settings %s, which taito_plugins cannot give; "+
		"add it under plugins: in taito.yaml with path: and settings: instead", manifest.Name, strings.Join(required, ", "))
}

// withProjectPlugins adds the plugins of taito.yaml, by manifest, after the
// plugins of taito_plugins, skipping manifests that these already enable.
func withProjectPlugins(enabled []enabledPlugin, manifests []string) []enabledPlugin {
	for _, path := range manifests {
		if !slices.ContainsFunc(
			enabled,
			func(plugin enabledPlugin) bool { return plugin.manifestFile() == path },
		) {
			enabled = append(
				enabled,
				enabledPlugin{name: filepath.Base(filepath.Dir(path)), file: path},
			)
		}
	}

	return enabled
}

// enabledPlugins finds the plugins that apply to environment in the order
// of the chain.
func enabledPlugins(environment string, plugins, roots []string) ([]enabledPlugin, error) {
	builtin := ""

	if len(roots) > 0 {
		builtin = roots[len(roots)-1]
	}

	if slices.Contains(plugins, "google-global") {
		plugins = append([]string{"google-global"}, plugins...)
	}

	seen := map[string]bool{}

	var enabled []enabledPlugin

	for _, spec := range plugins {
		if seen[spec] {
			continue
		}

		seen[spec] = true
		name, selector, _ := strings.Cut(spec, ":")

		if selector != "" && selector != environment &&
			(!strings.HasPrefix(selector, "-") || selector == "-"+environment) {
			continue
		}

		if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\") {
			return nil, fmt.Errorf("invalid plugin name %q", name)
		}

		directory, err := pluginDirectory(roots, name)

		if err != nil {
			return nil, err
		}

		if directory == "" && builtin != "" && builtinSteps.Has(name) {
			directory = filepath.Join(builtin, name)
		}

		isBuiltin := builtin != "" && directory != "" && directory == filepath.Join(builtin, name)
		enabled = append(
			enabled,
			enabledPlugin{name: name, directory: directory, builtin: isBuiltin},
		)
	}

	return enabled, nil
}

// workflowStages lists the handler files and Go steps of the enabled
// plugins for command by stage, sorted, without extension items.
func workflowStages(command string, enabled []enabledPlugin) ([3][]planEntry, error) {
	var stages [3][]planEntry

	for _, plugin := range enabled {
		if plugin.directory == "" {
			continue
		}

		hooks := filepath.Join(plugin.directory, "hooks")

		for index, stage := range []struct{ directory, prefix string }{
			{hooks, "pre-"}, {plugin.directory, command + "-"}, {hooks, "post-"},
		} {
			found, err := discoverHandlers(stage.directory, stage.prefix)

			if err != nil {
				return stages, err
			}

			for _, file := range found {
				stages[index] = append(stages[index], externalEntry(file))
			}
		}

		if !plugin.builtin {
			continue
		}

		for _, step := range builtinSteps.Steps(command, plugin.name) {
			// A Go step replaces a handler file of the same name.
			key := filepath.Join(plugin.directory, legacyFile(command, step))
			stage := &stages[step.Phase.Rank()]
			*stage = slices.DeleteFunc(
				*stage,
				func(entry planEntry) bool { return entry.Path == key },
			)
			*stage = append(*stage, workflow.Go(step, key))
		}
	}

	for _, stage := range stages {
		workflow.Sort(stage)
	}

	return stages, nil
}

func pluginDirectory(roots []string, name string) (string, error) {
	for _, root := range roots {
		if root == "" {
			continue
		}

		candidate := filepath.Join(root, name)
		info, err := os.Stat(candidate)

		if errors.Is(err, fs.ErrNotExist) {
			continue
		}

		if err != nil {
			return "", fmt.Errorf("inspect plugin %s: %w", candidate, err)
		}

		if info.IsDir() {
			return candidate, nil
		}
	}

	return "", nil
}

func discoverHandlers(directory, prefix string) ([]string, error) {
	items, err := os.ReadDir(directory)

	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("read plugin directory %s: %w", directory, err)
	}

	var handlers []string

	for _, item := range items {
		if item.IsDir() || !strings.HasPrefix(item.Name(), prefix) ||
			len(item.Name()) != len(prefix)+2 {
			continue
		}

		handlers = append(handlers, filepath.Join(directory, item.Name()))
	}

	return handlers, nil
}
