package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"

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

	if path == "" {
		// The error says what to do with a taito-config.sh, if there is one.
		_, err := app.load()

		return err
	}

	sources, err := remoteSources(path)

	if err != nil {
		return err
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

	if len(sources) == 0 {
		_, err = fmt.Fprintln(app.Stdout, "No remote plugins in", path)
	}

	return err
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
