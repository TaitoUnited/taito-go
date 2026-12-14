package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/TaitoUnited/taito-go/internal/extension"
	"github.com/TaitoUnited/taito-go/internal/extension/remote"
	"github.com/TaitoUnited/taito-go/internal/project"
)

// remotePlugin describes a remote plugin of taito.yaml and its cache entry.
type remotePlugin struct {
	Source string `json:"source"`
	Pin    string `json:"pin"`
	// Commit is the commit that a git ref resolved to when it was fetched.
	Commit   string `json:"commit,omitempty"`
	Checksum string `json:"sha256,omitempty"`
	Cached   bool   `json:"cached"`
	Manifest string `json:"manifest,omitempty"`
	Problem  string `json:"problem,omitempty"`
}

// remoteSources returns the remote plugin sources of taito.yaml at path.
func remoteSources(path string) ([]remote.Source, error) {
	sources, err := project.PluginSources(path)

	return slices.DeleteFunc(
		sources,
		func(source remote.Source) bool { return !source.Remote() },
	), err
}

// fetchPlugins fetches the remote plugins of taito.yaml. With update it
// fetches again those whose pin can move: branches, tags and abbreviated
// commits.
func (app *App) fetchPlugins(ctx context.Context, update bool) error {
	directory, err := app.workDir()

	if err != nil {
		return err
	}

	path, err := project.Find(directory, project.ConfigName)

	if err != nil {
		return err
	}

	legacyConfig, err := project.Find(directory, project.LegacyConfigName)

	if err != nil {
		return err
	}

	if path == "" && legacyConfig == "" {
		return fmt.Errorf("%w from %s", project.ErrConfigNotFound, directory)
	}

	var sources []remote.Source

	if path != "" {
		if sources, err = remoteSources(path); err != nil {
			return err
		}
	}

	cache := remote.NewCache(app.Stderr)
	fetched := map[string]bool{}

	for _, source := range sources {
		// Sources that share an entry are fetched once. A pin that cannot
		// move is not fetched again.
		_, err := cache.Lookup(source)
		pinned := update && source.Immutable() && err == nil
		entry, err := cache.Fetch(ctx, source, update && !fetched[source.Key()])

		if err != nil {
			return err
		}

		fetched[source.Key()] = true

		if _, err := entry.Manifest(source); err != nil {
			return err
		}

		description := describeEntry(entry)

		if pinned {
			description = describePinned(entry)
		}

		if _, err := fmt.Fprintf(app.Stdout, "%s: %s\n", source.Raw, description); err != nil {
			return err
		}
	}

	fetchedExtensions, err := app.fetchExtensions(ctx, path, legacyConfig, update)

	if err != nil {
		return err
	}

	if len(sources) == 0 && fetchedExtensions == 0 {
		_, err = fmt.Fprintln(
			app.Stdout,
			"No remote plugins or extensions in",
			cmp.Or(path, legacyConfig),
		)
	}

	return err
}

// fetchExtensions downloads the git and archive extensions of Taito CLI 1.x
// that taito_extensions and taito_global_extensions enable, in
// taito-config.sh, ~/.taito/taito-config.sh and the legacy sections of
// taito.yaml, into ~/.taito/extensions. It returns how many it found.
func (app *App) fetchExtensions(
	ctx context.Context,
	path, legacyConfig string,
	update bool,
) (int, error) {
	home, err := os.UserHomeDir()

	if err != nil {
		return 0, err
	}

	var legacy []*project.LegacyConfig

	if path != "" {
		file, err := app.load()

		if err != nil {
			return 0, err
		}

		for _, name := range slices.Concat([]string{project.LocalEnvironment}, file.Environments()) {
			if config, err := file.Resolve(name); err == nil && config.Legacy != nil {
				legacy = append(legacy, config.Legacy)
			}
		}
	}

	projectDir := filepath.Dir(cmp.Or(path, legacyConfig))
	cache := remote.NewCache(app.Stderr)
	root := filepath.Join(home, ".taito", "extensions")
	count := 0

	for _, check := range enabledExtensions(settingSources(legacyConfig, home, path, legacy), home, projectDir) {
		if _, downloaded := extension.Downloaded(check.Spec); !downloaded {
			continue
		}

		count++
		fetched, err := cache.FetchLegacyExtension(ctx, check.Spec, root, update)

		if err != nil {
			return count, err
		}

		description := "present, not fetched again; --update fetches it again"

		switch {
		case fetched.Commit != "":
			description = "fetched the default branch at commit " + fetched.Commit + ", which the spec does not pin"
		case fetched.Checksum != "":
			description = "fetched an archive with sha256 " + fetched.Checksum + ", which the spec does not pin"
		}

		if _, err := fmt.Fprintf(
			app.Stdout,
			"%s: %s (%s)\n",
			check.Spec,
			description,
			fetched.Directory,
		); err != nil {
			return count, err
		}
	}

	return count, nil
}

func describeEntry(entry remote.Entry) string {
	if entry.Commit != "" {
		return "cached at commit " + entry.Commit
	}

	return "cached, sha256 verified"
}

func describePinned(entry remote.Entry) string {
	if entry.Commit != "" {
		return "pinned to commit " + entry.Commit + ", up to date"
	}

	return "pinned to sha256 " + entry.Checksum + ", up to date"
}

// inspectRemotePlugins lists the remote plugins of taito.yaml with their
// cache status, without fetching them.
func inspectRemotePlugins(path string) []remotePlugin {
	sources, err := remoteSources(path)

	if err != nil {
		// The configuration error is reported on its own.
		return nil
	}

	cache := remote.NewCache(nil)
	plugins := make([]remotePlugin, 0, len(sources))

	for _, source := range sources {
		plugin := remotePlugin{Source: source.Raw, Pin: source.Pin()}
		entry, err := cache.Lookup(source)

		if err == nil {
			plugin.Cached, plugin.Commit, plugin.Checksum = true, entry.Commit, entry.Checksum
			plugin.Manifest, err = entry.Manifest(source)
		}

		if err != nil && !errors.Is(err, remote.ErrNotFetched) {
			plugin.Problem = err.Error()
		}

		plugins = append(plugins, plugin)
	}

	return plugins
}

func (plugin remotePlugin) summary() string {
	switch {
	case plugin.Problem != "":
		return plugin.Source + ": error: " + plugin.Problem
	case !plugin.Cached:
		return plugin.Source + ": missing; commands fetch it when they need it, or run '" + rootName + " extension fetch'"
	case plugin.Commit != "":
		return fmt.Sprintf(
			"%s: ref %s at commit %s, cached",
			plugin.Source,
			plugin.Pin,
			plugin.Commit,
		)
	default:
		return fmt.Sprintf("%s: sha256 %s verified, cached", plugin.Source, plugin.Checksum)
	}
}
