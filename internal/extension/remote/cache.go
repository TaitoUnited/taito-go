package remote

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/TaitoUnited/taito-go/internal/cliname"
	"github.com/TaitoUnited/taito-go/internal/extension"
	"github.com/TaitoUnited/taito-go/internal/fsutil"
	"github.com/TaitoUnited/taito-go/internal/process"
)

// Cache holds fetched plugins. DIR/KEY/source.json describes an entry and
// names its files, DIR/KEY/files-ID. Fetches fill a temporary directory,
// rename it into place and then replace source.json atomically, so readers
// see a complete entry or none, and an update does not remove the files
// that a running command reads.
type Cache struct {
	Dir string
	// Git runs git, as the user would, so that credential helpers and the
	// ssh agent work. An empty Name selects git.
	Git process.Tool
	// Client downloads archives. Nil selects a client with a timeout that
	// follows only https redirects.
	Client *http.Client
	// Notes receives a line before each fetch. Nil discards it.
	Notes io.Writer
	// Interactive lets git ask for credentials on the terminal.
	Interactive bool
	// MaxSize caps an archive and the files it extracts to. Zero selects
	// 256 MiB.
	MaxSize int64
}

const (
	metadataName   = "source.json"
	defaultMaxSize = 256 << 20
	maxEntries     = 50000
	// staleAge is when files that an update replaced, or that a failed
	// fetch left, are removed.
	staleAge = time.Hour
)

// Entry describes a fetched source.
type Entry struct {
	URL string `json:"url"`
	Pin string `json:"pin"`
	// Commit is what the ref of a git source resolved to.
	Commit string `json:"commit,omitempty"`
	// Checksum is the verified sha256 of an archive.
	Checksum string    `json:"sha256,omitempty"`
	Fetched  time.Time `json:"fetched"`
	Files    string    `json:"files"`
	// Dir holds the fetched files.
	Dir string `json:"-"`
}

// DefaultDir is the cache under the taito home: TAITO_HOME, or HOME, like
// the launcher. The launcher mounts its .taito into the tools container,
// where the same entries are found under the container's home.
func DefaultDir() string {
	home := cmp.Or(os.Getenv("TAITO_HOME"), os.Getenv("HOME"))

	if home == "" {
		home, _ = os.UserHomeDir()
	}

	return filepath.Join(home, ".taito", "plugins")
}

// NewCache returns the default cache, which writes fetching notes to notes
// and lets git ask for credentials when notes and stdin are a terminal.
func NewCache(notes io.Writer) Cache {
	return Cache{Dir: DefaultDir(), Notes: notes, Interactive: process.Interactive(notes)}
}

// Lookup returns the cache entry of source, or ErrNotFetched, also when
// its files have gone.
func (cache Cache) Lookup(source Source) (Entry, error) {
	directory := filepath.Join(cache.Dir, source.Key())
	data, err := os.ReadFile(filepath.Join(directory, metadataName))

	if errors.Is(err, fs.ErrNotExist) {
		return Entry{}, fmt.Errorf("%w: %s", ErrNotFetched, source)
	}

	if err != nil {
		return Entry{}, err
	}

	var entry Entry

	if err := json.Unmarshal(
		data,
		&entry,
	); err != nil || !strings.HasPrefix(entry.Files, "files-") ||
		!filepath.IsLocal(entry.Files) {
		return Entry{}, fmt.Errorf(
			"read %s: invalid cache entry; fetch it again with "+cliname.Command+" extension fetch --update",
			directory,
		)
	}

	entry.Dir = filepath.Join(directory, entry.Files)

	if info, err := os.Stat(entry.Dir); err != nil || !info.IsDir() {
		return Entry{}, fmt.Errorf("%w: %s", ErrNotFetched, source)
	}

	return entry, nil
}

// Manifest returns the manifest of source from the cache. With fetch it
// fetches a source that is not cached first; without, a missing source is
// ErrNotFetched.
func (cache Cache) Manifest(ctx context.Context, source Source, fetch bool) (string, error) {
	entry, err := cache.Lookup(source)

	if errors.Is(err, ErrNotFetched) && fetch {
		entry, err = cache.Fetch(ctx, source, false)
	}

	if err != nil {
		return "", err
	}

	return entry.Manifest(source)
}

// Locator returns Manifest with ctx and fetch, for project.LoadOptions.
func (cache Cache) Locator(ctx context.Context, fetch bool) func(Source) (string, error) {
	return func(source Source) (string, error) { return cache.Manifest(ctx, source, fetch) }
}

// Fetch fetches source into the cache unless it is there already. With
// update it fetches it again, which moves a branch or tag to its current
// commit; an Immutable source cannot move, so it is fetched again only when
// its entry is invalid. Nothing from the fetched files runs.
func (cache Cache) Fetch(ctx context.Context, source Source, update bool) (Entry, error) {
	if !source.Remote() {
		return Entry{}, fmt.Errorf("plugin source %q is a local path", source.Raw)
	}

	if !update || source.Immutable() {
		entry, err := cache.Lookup(source)

		if err == nil || (!update && !errors.Is(err, ErrNotFetched)) {
			return entry, err
		}
	}

	if cache.Notes != nil {
		_, _ = fmt.Fprintf(cache.Notes, "Fetching plugin %s from %s\n", source.Name(), source)
	}

	directory := filepath.Join(cache.Dir, source.Key())

	if err := os.MkdirAll(directory, 0o755); err != nil {
		return Entry{}, err
	}

	temp, err := os.MkdirTemp(directory, ".fetch-")

	if err != nil {
		return Entry{}, err
	}

	defer os.RemoveAll(temp)

	entry := Entry{URL: source.URL, Pin: source.Pin(), Fetched: time.Now().UTC()}

	if source.Kind == Git {
		entry.Commit, err = cache.fetchGit(ctx, source, temp)
	} else {
		entry.Checksum, err = cache.fetchArchive(ctx, source, temp)
	}

	if err == nil {
		err = checkSymlinks(temp)
	}

	if err != nil {
		return Entry{}, fmt.Errorf("fetch plugin %s: %w", source, err)
	}

	entry.Files = "files-" + strings.TrimPrefix(filepath.Base(temp), ".fetch-")
	entry.Dir = filepath.Join(directory, entry.Files)

	if err := os.Rename(temp, entry.Dir); err != nil {
		return Entry{}, err
	}

	return cache.install(source, entry, update)
}

// install makes the renamed files of entry the files of source. When
// another fetch installed the source first, its entry wins, unless this is
// an update.
func (cache Cache) install(source Source, entry Entry, update bool) (Entry, error) {
	directory := filepath.Dir(entry.Dir)
	existing, err := cache.Lookup(source)
	replaced := err == nil

	if replaced && !update {
		return existing, os.RemoveAll(entry.Dir)
	}

	err = fsutil.WriteAtomic(
		filepath.Join(directory, metadataName),
		0o644,
		func(out io.Writer) error {
			return json.NewEncoder(out).Encode(entry)
		},
	)

	if err != nil {
		return Entry{}, errors.Join(err, os.RemoveAll(entry.Dir))
	}

	// Files that an update replaced may still be in use for a while: they
	// are kept for staleAge from now, not from when they were fetched.
	if replaced {
		now := time.Now()
		_ = os.Chtimes(existing.Dir, now, now)
	}

	items, _ := os.ReadDir(directory)

	for _, item := range items {
		info, err := item.Info()

		if err == nil && item.IsDir() && item.Name() != entry.Files &&
			time.Since(info.ModTime()) > staleAge {
			_ = os.RemoveAll(filepath.Join(directory, item.Name()))
		}
	}

	return entry, nil
}

// Manifest returns the manifest of source in the fetched files: SUBDIR, a
// manifest file or its directory, or by default the manifest at the root or
// in the only top-level directory, as archives of a repository have one.
func (entry Entry) Manifest(source Source) (string, error) {
	root, err := filepath.EvalSymlinks(entry.Dir)

	if err != nil {
		return "", err
	}

	target := filepath.Join(root, filepath.FromSlash(source.Subdir))

	if source.Subdir == "" && !fileExists(filepath.Join(root, extension.ManifestName)) {
		if items, err := os.ReadDir(root); err == nil && len(items) == 1 && items[0].IsDir() {
			target = filepath.Join(root, items[0].Name())
		}
	}

	resolved, err := filepath.EvalSymlinks(target)

	if err != nil || !inside(root, resolved) {
		return "", fmt.Errorf(
			"plugin %s has no %s",
			source,
			cmp.Or(source.Subdir, extension.ManifestName),
		)
	}

	if info, err := os.Stat(resolved); err == nil && info.IsDir() {
		resolved = filepath.Join(resolved, extension.ManifestName)
	}

	if !fileExists(resolved) {
		return "", fmt.Errorf("plugin %s has no %s; point :SUBDIR at the directory of the manifest",
			source, filepath.ToSlash(filepath.Join(source.Subdir, extension.ManifestName)))
	}

	return resolved, nil
}

// checkSymlinks rejects absolute symbolic links, which would depend on the
// machine, relative ones that point outside root, and ones that do not
// resolve.
func checkSymlinks(root string) error {
	resolved, err := filepath.EvalSymlinks(root)

	if err != nil {
		return err
	}

	return filepath.WalkDir(resolved, func(path string, item fs.DirEntry, err error) error {
		if err != nil || item.Type()&fs.ModeSymlink == 0 {
			return err
		}

		relative, _ := filepath.Rel(resolved, path)
		link, err := os.Readlink(path)

		if err == nil && filepath.IsAbs(link) {
			return absoluteLink(filepath.ToSlash(relative), link)
		}

		if err == nil && !inside(resolved, filepath.Join(filepath.Dir(path), link)) {
			return outsideLink(filepath.ToSlash(relative))
		}

		target, err := filepath.EvalSymlinks(path)

		if err != nil {
			return fmt.Errorf(
				"symbolic link %s to %s does not resolve",
				filepath.ToSlash(relative),
				link,
			)
		}

		if !inside(resolved, target) {
			return outsideLink(filepath.ToSlash(relative))
		}

		return nil
	})
}

func outsideLink(name string) error {
	return fmt.Errorf("symbolic link %s points outside the plugin", name)
}

func absoluteLink(name, target string) error {
	return fmt.Errorf(
		"symbolic link %s points to the absolute path %s; plugins may contain only relative links",
		name,
		target,
	)
}

// inside reports whether path is root or below it.
func inside(root, path string) bool {
	relative, err := filepath.Rel(root, path)
	return err == nil && filepath.IsLocal(relative)
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}
