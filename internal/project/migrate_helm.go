package project

import (
	"cmp"
	"io/fs"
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

// The helm plugin of the Bash version deployed the chart of scripts/helm
// with the values files scripts/helm.yaml and scripts/helm-${taito_env}.yaml,
// where taito_env is the environment whose settings the target runs with
// (dev for pr-123, prod for canary), and set the names of the environment,
// the zone, the project and the image tag with --set, both under global and
// at the top level. Its override for the target itself
// (scripts/helm-${taito_target_env%%-*}.yaml) never applied, as the test
// compared the target with itself. The migration writes the release with
// the same values files, and the values that --set gave in a file of its
// own that the release renders last.

// helmChart is the chart of the Bash version, relative to the project.
const helmChart = "scripts/helm"

// HelmSetFile is the values file in which the migration writes the values
// that the helm plugin of the Bash version set on the command line.
const HelmSetFile = "scripts/helm-set.yaml"

// helmSetValues are the values that the helm plugin of the Bash version
// set with --set, by their path under global and at the top level, with
// the setting that each took. The plugin also set build.imageTag, which
// imageTagValue sets (see imageTagPaths), build.version to nothing and
// build.commit to TODO, which the migration leaves out.
var helmSetValues = []struct{ path, setting string }{
	{"env", "taito_target_env"},
	{"zone.name", "taito_zone"},
	{"zone.provider", "taito_provider"},
	{"zone.providerRegion", "taito_provider_region"},
	{"zone.providerZone", "taito_provider_zone"},
	{"zone.namespace", "taito_namespace"},
	{"zone.resourceNamespace", "taito_resource_namespace"},
	{"project.name", "taito_project"},
	{"project.company", "taito_company"},
	{"project.family", "taito_family"},
	{"project.application", "taito_application"},
	{"project.suffix", "taito_suffix"},
}

// imageTagPaths are the values of the chart that get the image tag, as the
// helm plugin set build.imageTag and global.build.imageTag: the global one
// when the chart reads global values, and the top-level one when it reads
// build or nothing global. They go to imageTagValue, not to HelmSetFile,
// so that a release without an image tag does not fail on its rendered
// files.
func (m *migrator) imageTagPaths() any {
	global, top := chartReads(m.directory)

	var paths []any

	if top["build"] || !global {
		paths = append(paths, "build.imageTag")
	}

	if global {
		paths = append(paths, "global.build.imageTag")
	}

	if len(paths) == 1 {
		return paths[0]
	}

	return paths
}

// helmRelease tells whether an environment deploys the chart of the Bash
// version with the helm plugin.
func (m *migrator) helmRelease(environment string, full map[string]string) bool {
	return pluginEnabled(pluginList(full), "helm", environment) &&
		isFile(filepath.Join(m.directory, filepath.FromSlash(helmChart), "Chart.yaml")) &&
		ValidName(full["taito_project"])
}

// helmUsed tells whether some environment or sample deploys the chart.
func (m *migrator) helmUsed() bool {
	for environment, full := range m.full {
		if m.helmRelease(environment, full) {
			return true
		}
	}

	return false
}

// settingsEnvironment is what the names of the files of the settings
// environment of the Bash version, taito_env, read in taito.yaml:
// ${env.name} when every environment runs with its own settings, and the
// variable of taito_env when one runs with those of another, such as pr-123
// as dev.
func (m *migrator) settingsEnvironment() string {
	if name := m.needed["taito_env"]; name != "" && m.names.to["taito_env"] != TaitoEnv {
		return valuePrefix + name + "}"
	}

	return envName
}

// settingsFile replaces the name of the settings environment in a file name
// of taito.yaml with the value of an environment.
func (m *migrator) settingsFile(name, environment string) string {
	if variable := m.needed["taito_env"]; variable != "" {
		name = strings.ReplaceAll(
			name,
			valuePrefix+variable+"}",
			cmp.Or(m.full[environment]["taito_env"], environment),
		)
	}

	return strings.ReplaceAll(name, envName, environment)
}

// helmSettings are the settings that the files of the Helm release read as
// variables: taito_env when an environment runs with the settings of
// another, and those of helmSetValues that the chart reads and some
// environment sets. decideVariables makes them variables.
func (m *migrator) helmSettings() []string {
	if !m.helmUsed() {
		return nil
	}

	var settings []string

	if m.names.to["taito_env"] != TaitoEnv {
		settings = append(settings, "taito_env")
	}

	for _, value := range m.helmSetPaths() {
		if value.setting == "" || provided(m.names.renamed(value.setting)) ||
			value.setting == "taito_namespace" {
			continue
		}

		for _, full := range m.full {
			if full[value.setting] != "" {
				settings = append(settings, value.setting)
				break
			}
		}
	}

	return slices.Compact(slices.Sorted(slices.Values(settings)))
}

// chartReads tells what the chart of the Bash version reads of the values
// that the helm plugin set: global when the chart or a subchart can read
// global values, and the top-level keys, such as env, that its own
// templates or values.yaml name. A chart with dependencies counts as one
// that reads global values, as the migration cannot see a subchart that
// is not in the project.
func chartReads(directory string) (global bool, top map[string]bool) {
	top = map[string]bool{}
	chart := filepath.Join(directory, filepath.FromSlash(helmChart))

	for _, file := range []string{"Chart.yaml", "requirements.yaml"} {
		var parsed struct {
			Dependencies []any `yaml:"dependencies"`
		}

		if data, err := os.ReadFile(filepath.Join(chart, file)); err == nil &&
			yaml.Unmarshal(data, &parsed) == nil && len(parsed.Dependencies) > 0 {
			global = true
		}
	}

	if info, err := os.Stat(filepath.Join(chart, "charts")); err == nil && info.IsDir() {
		global = true
	}

	if data, err := os.ReadFile(filepath.Join(chart, "values.yaml")); err == nil {
		var values map[string]any

		if yaml.Unmarshal(data, &values) == nil {
			for key := range values {
				top[key] = true
			}
		}
	}

	// The templates are read through a root, which keeps a link from
	// leading out of the chart; a file that cannot be read is skipped.
	if root, err := os.OpenRoot(chart); err == nil {
		defer func() { _ = root.Close() }()

		_ = fs.WalkDir(
			root.FS(),
			"templates",
			func(file string, entry fs.DirEntry, err error) error {
				if err != nil {
					return fs.SkipDir
				}

				if entry.IsDir() {
					return nil
				}

				if data, readErr := root.ReadFile(file); readErr == nil {
					for _, match := range chartValue.FindAllStringSubmatch(string(data), -1) {
						top[match[1]] = true
					}
				}

				return nil
			},
		)
	}

	return global || top["global"], top
}

// chartValue is a value that a template of a chart reads, such as
// .Values.global.env, by the first key.
var chartValue = regexp.MustCompile(`\.Values\.([A-Za-z_][A-Za-z0-9_]*)`)

// helmSetValue is a value of HelmSetFile: its path, the setting that it
// takes and whether it goes under global.
type helmSetValue struct {
	path, setting string
	global        bool
}

// helmSetPaths are the values of helmSetValues that the chart reads: all of
// them under global when it reads global values, and those whose first key
// its templates or values.yaml name at the top level.
func (m *migrator) helmSetPaths() []helmSetValue {
	global, top := chartReads(m.directory)

	var paths []helmSetValue

	for _, value := range helmSetValues {
		if global {
			paths = append(paths, helmSetValue{value.path, value.setting, true})
		}
	}

	for _, value := range helmSetValues {
		first, _, _ := strings.Cut(value.path, ".")

		if top[first] {
			paths = append(paths, helmSetValue{value.path, value.setting, false})
		}
	}

	return paths
}

// helmSetReference is what HelmSetFile writes for a setting: the TAITO_*
// value or the variable that stands for it, or "" for a literal empty
// value when no environment sets it, and false when it cannot be read.
func (m *migrator) helmSetReference(setting string) (string, bool) {
	switch {
	case setting == "taito_namespace":
		return "${" + TaitoNamespace + "}", true
	case provided(m.names.renamed(setting)):
		return "${" + m.names.renamed(setting) + "}", true
	case m.needed[setting] != "":
		return "${" + m.needed[setting] + "}", true
	}

	for _, full := range m.full {
		if full[setting] != "" {
			return "", false
		}
	}

	return "", true
}

// helmSetLines are the lines of HelmSetFile, or nil when the chart reads
// none of the values.
func (m *migrator) helmSetLines() []string {
	paths := m.helmSetPaths()

	if len(paths) == 0 {
		return nil
	}

	tree := map[string]any{}
	scalars := m.valuesScalars()

	for _, value := range paths {
		reference, ok := m.helmSetReference(value.setting)

		if !ok {
			continue
		}

		keys := strings.Split(value.path, ".")

		if value.global {
			keys = append([]string{"global"}, keys...)
		}

		// A values file of the project that gives a parent of the value a
		// scalar, such as global.project: NAME, which the templates read
		// as it is, keeps it: a mapping in its place would break them.
		if slices.ContainsFunc(
			valueParents(keys),
			func(prefix string) bool { return scalars[prefix] },
		) {
			continue
		}

		node := tree

		for _, key := range keys[:len(keys)-1] {
			child, _ := node[key].(map[string]any)

			if child == nil {
				child = map[string]any{}
				node[key] = child
			}

			node = child
		}

		node[keys[len(keys)-1]] = reference
	}

	lines := []string{
		"# The values that the helm plugin of Taito CLI (Bash) set with --set.",
		"# Written by taito-go config migrate; deployments.helm renders this",
		"# file after the other values files, as --set came after them.",
	}

	var write func(node map[string]any, indent string)

	write = func(node map[string]any, indent string) {
		for _, key := range slices.Sorted(maps.Keys(node)) {
			switch value := node[key].(type) {
			case map[string]any:
				lines = append(lines, indent+key+":")
				write(value, indent+"  ")
			case string:
				lines = append(lines, indent+key+": "+strconv.Quote(value))
			}
		}
	}

	write(tree, "")

	return lines
}

// helmSetEdits writes HelmSetFile, unless the project has it already, and
// tells whether the release renders it.
func (m *migrator) helmSetEdits() ([]FileEdit, bool) {
	if !m.helmUsed() {
		return nil, false
	}

	lines := m.helmSetLines()

	if isFile(filepath.Join(m.directory, filepath.FromSlash(HelmSetFile))) {
		return nil, true
	}

	if len(lines) == 0 {
		return nil, false
	}

	edits := make([]FileEdit, len(lines))

	for index, line := range lines {
		edits[index] = FileEdit{File: HelmSetFile, Line: index + 1, New: line}
	}

	return edits, true
}

// chartFile tells whether a project file is part of a Helm chart: a
// directory above it, inside the project, has a Chart.yaml. The migration
// does not edit charts.
func (m *migrator) chartFile(file string) bool {
	for directory := path.Dir(file); directory != "." && directory != "/"; directory = path.Dir(directory) {
		if isFile(filepath.Join(m.directory, filepath.FromSlash(directory), "Chart.yaml")) {
			return true
		}
	}

	return false
}

// valueParents are the paths of the parents of a value, such as global and
// global.project for global.project.name.
func valueParents(keys []string) []string {
	paths := make([]string, 0, len(keys)-1)

	for index := 1; index < len(keys); index++ {
		paths = append(paths, strings.Join(keys[:index], "."))
	}

	return paths
}

// valuesScalars are the paths that the values files of the Helm release of
// the Bash version, scripts/helm*.yaml, give a value other than a mapping.
func (m *migrator) valuesScalars() map[string]bool {
	scalars := map[string]bool{}
	files, _ := filepath.Glob(filepath.Join(m.directory, "scripts", "helm*.yaml"))

	var walk func(node map[string]any, path string)

	walk = func(node map[string]any, path string) {
		for key, value := range node {
			child, nested := value.(map[string]any)

			if !nested {
				scalars[path+key] = true
				continue
			}

			walk(child, path+key+".")
		}
	}

	for _, file := range files {
		if filepath.Base(file) == filepath.Base(HelmSetFile) {
			continue
		}

		var values map[string]any

		if data, err := os.ReadFile(file); err == nil && yaml.Unmarshal(data, &values) == nil {
			walk(values, "")
		}
	}

	return scalars
}
