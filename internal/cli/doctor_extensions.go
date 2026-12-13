package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/bridge"
	"github.com/TaitoUnited/taito-go/internal/extension"
	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/ui"
)

// extensionCheck describes an enabled extension.
type extensionCheck struct {
	Spec      string `json:"spec"`
	Source    string `json:"source"`
	Directory string `json:"directory,omitempty"`
	// Plugins lists the plugins of the extension; legacy ones have handler
	// files.
	Plugins []extensionPlugin `json:"plugins,omitempty"`
	Problem string            `json:"problem,omitempty"`
}

type extensionPlugin struct {
	Name     string   `json:"name"`
	Manifest bool     `json:"manifest,omitempty"`
	Handlers []string `json:"legacyHandlers,omitempty"`
}

// settingSource is a place that enables plugins and extensions.
type settingSource struct {
	name   string
	lookup func(variable string) string
}

// settingSources lists the environment, the literal settings of the project
// and global taito-config.sh files, and the legacy sections of taito.yaml.
func settingSources(projectConfig, home, nativeConfig string, legacy []*project.LegacyConfig) []settingSource {
	sources := []settingSource{{"environment", os.Getenv}}
	// A missing global configuration enables nothing: LegacySetting finds
	// no value in a file it cannot read.
	for _, path := range []string{projectConfig, filepath.Join(home, ".taito", project.LegacyConfigName)} {
		if path != "" {
			sources = append(sources, settingSource{path, func(variable string) string {
				value, _, _ := project.LegacySetting(path, variable)
				return value
			}})
		}
	}

	if len(legacy) > 0 {
		sources = append(sources, settingSource{nativeConfig, func(variable string) string {
			var values []string

			for _, settings := range legacy {
				if variable == "taito_plugins" {
					values = append(values, settings.Plugins...)
				} else {
					values = append(values, settings.Variables[variable])
				}
			}

			return strings.Join(values, " ")
		}})
	}

	return sources
}

// enabledExtensions finds the extensions that taito_extensions and
// taito_global_extensions enable in the sources.
func enabledExtensions(sources []settingSource, home, projectDir string) []extensionCheck {
	seen := map[string]bool{}

	var checks []extensionCheck

	for _, from := range sources {
		for _, variable := range []string{"taito_extensions", "taito_global_extensions"} {
			for _, spec := range strings.Fields(from.lookup(variable)) {
				if seen[spec] {
					continue
				}

				seen[spec] = true
				checks = append(checks, inspectExtension(spec, variable, from.name, home, projectDir))
			}
		}
	}

	return checks
}

// checkAnchors checks the steps of the version 2 extensions that the
// sources enable, like the planner places them: in the plugins of
// taito_plugins and taito_global_plugins of the extensions found locally,
// then the plugins of taito.yaml by manifest.
func checkAnchors(sources []settingSource, extensions []extensionCheck, manifests []string) ([]bridge.AnchorProblem, error) {
	var plugins, roots []string

	for _, from := range sources {
		plugins = append(plugins, strings.Fields(from.lookup("taito_plugins")+" "+from.lookup("taito_global_plugins"))...)
	}

	for _, check := range extensions {
		if check.Problem == "" {
			roots = append(roots, check.Directory)
		}
	}

	if len(roots)+len(manifests) == 0 {
		return nil, nil
	}

	return bridge.CheckAnchors(append(plugins, "basic"), append(roots, builtinPlugins()), manifests)
}

// writeAnchorProblems writes the problems of extension steps as lines of a
// report.
func writeAnchorProblems(text *ui.Fields, problems []bridge.AnchorProblem) {
	for _, problem := range problems {
		text.Add("Extension", severity(problem)+problem.String())
	}
}

func severity(problem bridge.AnchorProblem) string {
	if problem.Error {
		return "error: "
	}

	return "warning: "
}

// validateExtensions checks the steps of the version 2 extensions that the
// project enables in any environment. It prints warnings and returns the
// errors.
func (app *App) validateExtensions(file project.File) error {
	var legacy []*project.LegacyConfig
	var manifests []string

	// The base configuration is that of the environments the compatibility
	// runtime runs without their own entry, such as zone; local is that of
	// a command without --env.
	names := append([]string{""}, file.Environments()...)

	if !slices.Contains(names, project.LocalEnvironment) {
		names = append(names, project.LocalEnvironment)
	}

	for _, sample := range file.Samples("") {
		if sample.Name != sample.Entry {
			names = append(names, sample.Name)
		}
	}

	for _, name := range names {
		var config project.Effective
		var err error

		if name == "" {
			config, err = file.ResolveBase("")
		} else {
			config, err = file.Resolve(name)
		}

		if err != nil {
			return err
		}

		if config.Legacy != nil {
			legacy = append(legacy, config.Legacy)
		}

		manifests = appendManifests(manifests, config.Plugins)
	}

	home, err := os.UserHomeDir()

	if err != nil {
		return err
	}

	projectDir := filepath.Dir(file.Path)
	legacyConfig, err := project.Find(projectDir, project.LegacyConfigName)

	if err != nil {
		return err
	}

	sources := settingSources(legacyConfig, home, file.Path, legacy)
	problems, err := checkAnchors(sources, enabledExtensions(sources, home, projectDir), manifests)

	if err != nil {
		return err
	}

	var errs []error

	for _, problem := range problems {
		if problem.Error {
			errs = append(errs, errors.New(problem.String()))
		} else if _, err := fmt.Fprintln(app.Stderr, severity(problem)+problem.String()); err != nil {
			return err
		}
	}

	return errors.Join(errs...)
}

// appendManifests adds the manifests of plugins that are not in manifests.
func appendManifests(manifests []string, plugins []project.Plugin) []string {
	for _, plugin := range plugins {
		if !slices.Contains(manifests, plugin.Manifest) {
			manifests = append(manifests, plugin.Manifest)
		}
	}

	return manifests
}

func inspectExtension(spec, variable, source, home, projectDir string) extensionCheck {
	check := extensionCheck{Spec: spec, Source: source, Directory: extension.Directory(spec, home, projectDir)}
	plugins, err := extension.Inspect(check.Directory)

	if err != nil {
		check.Problem = missingExtension(spec, variable, home, err)
		return check
	}

	for _, plugin := range plugins {
		found := extensionPlugin{Name: plugin.Name, Manifest: plugin.Manifest != ""}

		for _, handler := range plugin.Handlers {
			found.Handlers = append(found.Handlers, handler.Name())
		}

		check.Plugins = append(check.Plugins, found)
	}

	return check
}

// missingExtension describes how to get an extension that is not in its
// directory. Nothing fetches git and archive extensions when a command
// runs: 'taito upgrade' downloads those of taito_global_extensions.
func missingExtension(spec, variable, home string, err error) string {
	extensions := filepath.Join(home, ".taito", "extensions")
	directory := extension.Directory(spec, home, "")

	var source string

	switch {
	case strings.HasPrefix(spec, "git@"):
		repository := extension.ParseGitSpec(spec)
		source = "clone " + repository.URL + " into " + filepath.Join(extensions, repository.Name)
	case strings.HasSuffix(spec, "gz"):
		source = "extract " + spec[strings.LastIndex(spec, "=")+1:] + " into " + extensions
	default:
		return err.Error()
	}

	if variable == "taito_global_extensions" {
		return fmt.Sprintf("not found in %s; run 'taito upgrade' to download it, or %s", directory, source)
	}

	return fmt.Sprintf("not found in %s; %s", directory, source)
}

// legacyHandlers counts the handler files of the extension.
func (check extensionCheck) legacyHandlers() int {
	count := 0

	for _, plugin := range check.Plugins {
		count += len(plugin.Handlers)
	}

	return count
}

func (check extensionCheck) summary() string {
	if check.Problem != "" {
		return check.Spec + ": " + check.Problem
	}

	var names []string

	for _, plugin := range check.Plugins {
		names = append(names, plugin.Name)
	}

	text := fmt.Sprintf("%s (%s): plugins %s", check.Spec, check.Directory, strings.Join(names, ", "))

	if len(names) == 0 {
		text = fmt.Sprintf("%s (%s): no plugins with handler files or a %s", check.Spec, check.Directory, extension.ManifestName)
	}

	if count := check.legacyHandlers(); count > 0 {
		text += fmt.Sprintf("; %d legacy handler files, convert with 'taito extension migrate %s'", count, check.Directory)
	}

	return text
}
