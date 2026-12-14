// Package extension reads Taito CLI extensions: directories of plugins that
// add commands, workflow steps and hooks to projects.
//
// Legacy extensions are directories of executables named after the
// commands and hooks they implement (COMMAND-NN, hooks/pre-NN and
// hooks/post-NN), which the runtime runs as workflow steps placed by their
// number. Version 2 extensions declare the same in a taito-plugin.yaml
// manifest instead; see Manifest.
package extension

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// ManifestName is the file name of a plugin manifest.
const ManifestName = "taito-plugin.yaml"

// Handler is an executable of a legacy extension plugin.
type Handler struct {
	// Command is the command that the handler implements, such as
	// env-apply, or empty for hooks.
	Command string
	// Hook is "pre" or "post" for hooks.
	Hook  string
	Order int
	Path  string
}

// Name is the file name of the handler relative to its plugin, such as
// env-apply-25 or hooks/pre-50.
func (handler Handler) Name() string {
	if handler.Hook != "" {
		return fmt.Sprintf("hooks/%s-%02d", handler.Hook, handler.Order)
	}

	return fmt.Sprintf("%s-%02d", handler.Command, handler.Order)
}

// Plugin is a plugin directory of an extension.
type Plugin struct {
	Name      string
	Directory string
	// Manifest is the path of the plugin's taito-plugin.yaml, if any.
	Manifest string
	Handlers []Handler
}

// Legacy reports whether the plugin has handler files.
func (plugin Plugin) Legacy() bool {
	return len(plugin.Handlers) > 0
}

var handlerFile = regexp.MustCompile(`^([a-z0-9_][a-z0-9_-]*)-([0-9]{2})$`)

// Inspect lists the plugins of an extension directory, sorted by name.
func Inspect(directory string) ([]Plugin, error) {
	entries, err := os.ReadDir(directory)

	if err != nil {
		return nil, fmt.Errorf("read extension %s: %w", directory, err)
	}

	var plugins []Plugin

	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}

		plugin, err := inspectPlugin(entry.Name(), filepath.Join(directory, entry.Name()))

		if err != nil {
			return nil, err
		}

		if plugin.Manifest != "" || plugin.Legacy() {
			plugins = append(plugins, plugin)
		}
	}

	return plugins, nil
}

func inspectPlugin(name, directory string) (Plugin, error) {
	plugin := Plugin{Name: name, Directory: directory}

	if manifest := filepath.Join(directory, ManifestName); fileExists(manifest) {
		plugin.Manifest = manifest
	}

	for _, sub := range []string{"", "hooks"} {
		entries, err := os.ReadDir(filepath.Join(directory, sub))

		if errors.Is(err, fs.ErrNotExist) {
			continue
		}

		if err != nil {
			return Plugin{}, fmt.Errorf("read plugin %s: %w", directory, err)
		}

		for _, entry := range entries {
			match := handlerFile.FindStringSubmatch(entry.Name())

			if entry.IsDir() || match == nil {
				continue
			}

			order, _ := strconv.Atoi(match[2])
			handler := Handler{
				Command: match[1],
				Order:   order,
				Path:    filepath.Join(directory, sub, entry.Name()),
			}

			if sub == "hooks" {
				if match[1] != "pre" && match[1] != "post" {
					continue
				}

				handler.Hook, handler.Command = match[1], ""
			}

			plugin.Handlers = append(plugin.Handlers, handler)
		}
	}

	slices.SortFunc(
		plugin.Handlers,
		func(a, b Handler) int { return strings.Compare(a.Name(), b.Name()) },
	)

	return plugin, nil
}

// PluginsWithoutSteps are the names of Taito CLI 1.x plugins that the
// compatibility runtime accepts in taito_plugins and legacy.plugins but
// that add no steps: neither Go steps nor handler files implement them,
// as their 1.x directories were empty or held only a README. config
// validate, doctor and config migrate warn about them.
var PluginsWithoutSteps = []string{
	"aws-storage",
	"azure-monitoring",
	"azure-storage",
	"do-storage",
	"gcp-global",
	"gitlab-ci",
	"istio",
	"jenkins-ci",
	"knative",
	"kube-secrets",
	"make",
	"tekton-ci",
	"vault-secrets",
}

// Directory returns the local directory of an extension spec as the
// launcher resolves it: git repositories and archives are under
// ~/.taito/extensions (see Downloaded), local paths may start with ~ or ./
// (relative to the project).
func Directory(spec, home, project string) string {
	if relative, ok := Downloaded(spec); ok {
		return filepath.Join(home, ".taito", "extensions", relative)
	}

	local := strings.Replace(spec, "~", home, 1)

	if rest, ok := strings.CutPrefix(local, "./"); ok {
		local = filepath.Join(project, rest)
	}

	return local
}

// Downloaded returns the directory of a git or archive extension spec
// relative to ~/.taito/extensions, where taito::core::download of the 1.x
// launcher puts it, and whether the spec is one of these. A git spec, such
// as git@github.com:org/repo.git/folder, is cloned to REPO and its
// extension is in REPO/FOLDER; an archive spec, such as
// name=https://example.com/name.tar.gz, is extracted to NAME.
func Downloaded(spec string) (string, bool) {
	switch {
	case strings.HasPrefix(spec, "git@"):
		repository := ParseGitSpec(spec)

		return filepath.Join(repository.Name, repository.Folder), true
	case strings.HasSuffix(spec, "gz"):
		folder := spec

		if i := strings.LastIndex(spec, "="); i >= 0 {
			folder = spec[:i]
		}

		return filepath.Clean(folder), true
	default:
		return "", false
	}
}

// GitSpec is a git extension spec of the 1.x launcher split into its parts.
type GitSpec struct {
	// URL is the repository to clone, such as git@github.com:org/repo.git.
	URL string
	// Name is the directory under ~/.taito/extensions that the repository
	// is cloned to: the path after the first slash up to .git, such as
	// repo.
	Name string
	// Folder is the extension directory within the repository, empty for
	// its root.
	Folder string
}

// ParseGitSpec splits a git spec, such as
// git@github.com:org/repo.git/folder, like taito::core::parse_git_repo_url
// and parse_git_repo_name of the 1.x launcher. The folder is what follows
// the .git that ends the name. The launcher has no syntax for a branch or
// tag: it clones the default branch.
func ParseGitSpec(spec string) GitSpec {
	end := strings.LastIndex(spec, ".git")

	if end < 0 {
		return GitSpec{URL: spec + ".git", Name: spec[strings.Index(spec, "/")+1:]}
	}

	// ${1#*/} keeps the whole spec when it has no slash, and the name
	// ends at the last .git after it.
	name := spec[strings.Index(spec, "/")+1:]

	if i := strings.LastIndex(name, ".git"); i >= 0 {
		name = name[:i]
	}

	return GitSpec{
		URL:    spec[:end] + ".git",
		Name:   name,
		Folder: strings.Trim(spec[end+len(".git"):], "/"),
	}
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
