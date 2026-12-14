package remote

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/extension"
)

// LegacyExtension is a git or archive extension of taito_extensions or
// taito_global_extensions, which the compatibility runtime finds under
// ~/.taito/extensions.
type LegacyExtension struct {
	Spec string `json:"spec"`
	// Directory is where the extension is: the clone of a git repository,
	// or the directory of an archive.
	Directory string `json:"directory"`
	// Commit is the commit of the default branch of a fetched git
	// repository, and Checksum the sha256 of a fetched archive.
	Commit   string `json:"commit,omitempty"`
	Checksum string `json:"sha256,omitempty"`
	// Fetched tells that the extension was downloaded now; false means
	// that it was there already.
	Fetched bool `json:"fetched"`
}

// gitSpecPattern matches the git specs of Taito CLI 1.x,
// git@HOST:ORG/REPO.git[/FOLDER].
var gitSpecPattern = regexp.MustCompile(
	`^git@[A-Za-z0-9][A-Za-z0-9.-]*:[A-Za-z0-9_][A-Za-z0-9_./-]*$`,
)

// legacyTarget returns the directory of a spec under root, and what to
// fetch: the URL of the repository or archive and, for an archive, the
// directory that it must have at its top level.
func legacyTarget(spec, root string) (target, address, folder string, git bool, err error) {
	relative, downloaded := extension.Downloaded(spec)

	if !downloaded {
		return "", "", "", false, fmt.Errorf(
			"extension %q is a local directory, which is not downloaded",
			spec,
		)
	}

	if strings.HasPrefix(spec, "git@") {
		repository := extension.ParseGitSpec(spec)

		if !gitSpecPattern.MatchString(spec) || strings.Contains(spec, "..") ||
			!filepath.IsLocal(repository.Name) ||
			repository.Name == "" {
			return "", "", "", false, fmt.Errorf(
				"extension %q: write git extensions as git@HOST:ORG/REPO.git[/FOLDER]",
				spec,
			)
		}

		return filepath.Join(
			root,
			filepath.FromSlash(repository.Name),
		), repository.URL, "", true, nil
	}

	name, address, found := strings.Cut(spec, "=")

	switch {
	case !found || name == "" || strings.ContainsAny(name, `/\`) || !filepath.IsLocal(name) || strings.HasPrefix(name, "."):
		return "", "", "", false, fmt.Errorf(
			"extension %q: write archive extensions as NAME=https://HOST/PATH.tar.gz",
			spec,
		)
	case !strings.HasPrefix(address, "https://"):
		return "", "", "", false, fmt.Errorf(
			"extension %q: download archives over https only",
			spec,
		)
	}

	return filepath.Join(root, relative), address, name, false, nil
}

// FetchLegacyExtension downloads a git or archive extension of Taito CLI
// 1.x into root, ~/.taito/extensions, where the compatibility runtime finds
// it: the default branch of a repository into REPO, as 1.x cloned it, or
// an archive whose top-level directory is NAME into NAME. An extension
// that is there already stays unless update is set, which downloads it
// again. The specs have no pin, so nothing can be verified beyond https
// and the host's credentials: the result names the commit or checksum
// that was fetched. Git runs hardened, as for the plugin cache, archives
// are extracted without leaving the directory, and nothing that is
// downloaded runs.
func (cache Cache) FetchLegacyExtension(
	ctx context.Context,
	spec, root string,
	update bool,
) (LegacyExtension, error) {
	target, address, folder, git, err := legacyTarget(spec, root)

	if err != nil {
		return LegacyExtension{}, err
	}

	result := LegacyExtension{
		Spec:      spec,
		Directory: extension.Directory(spec, filepath.Dir(filepath.Dir(root)), ""),
	}

	if info, err := os.Stat(target); err == nil && info.IsDir() && !update {
		return result, nil
	}

	if cache.Notes != nil {
		_, _ = fmt.Fprintf(cache.Notes, "Fetching extension %s\n", spec)
	}

	if err := os.MkdirAll(root, 0o755); err != nil {
		return LegacyExtension{}, err
	}

	temp, err := os.MkdirTemp(root, ".fetch-")

	if err != nil {
		return LegacyExtension{}, err
	}

	defer os.RemoveAll(temp)

	files := temp

	if git {
		result.Commit, err = cache.fetchGit(ctx, Source{Kind: Git, URL: address, Ref: "HEAD"}, temp)
	} else {
		files, result.Checksum, err = cache.fetchLegacyArchive(ctx, address, folder, temp)
	}

	if err == nil {
		err = checkSymlinks(files)
	}

	if err != nil {
		return LegacyExtension{}, fmt.Errorf("fetch extension %s: %w", spec, err)
	}

	result.Fetched = true

	return result, replaceDirectory(files, target)
}

// fetchLegacyArchive downloads an archive and extracts it into temp. It
// returns the directory folder of the archive.
func (cache Cache) fetchLegacyArchive(
	ctx context.Context,
	address, folder, temp string,
) (string, string, error) {
	archive, sum, err := cache.download(ctx, address, temp)

	if err != nil {
		return "", "", err
	}

	defer os.Remove(archive.Name())
	defer archive.Close()

	extracted := filepath.Join(temp, "files")

	if err := extract(archive, extracted, cmp.Or(cache.MaxSize, defaultMaxSize)); err != nil {
		return "", "", err
	}

	files := filepath.Join(extracted, folder)

	if info, err := os.Lstat(files); err != nil || !info.IsDir() {
		return "", "", fmt.Errorf(
			"the archive has no directory %s at its top level, where Taito CLI 1.x expects the extension",
			folder,
		)
	}

	return files, sum, nil
}

// replaceDirectory moves files to target, replacing what is there.
func replaceDirectory(files, target string) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}

	old := ""

	if _, err := os.Lstat(target); err == nil {
		old = target + ".old"

		if err := os.RemoveAll(old); err != nil {
			return err
		}

		if err := os.Rename(target, old); err != nil {
			return err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	if err := os.Rename(files, target); err != nil {
		if old != "" {
			err = errors.Join(err, os.Rename(old, target))
		}

		return err
	}

	if old != "" {
		return os.RemoveAll(old)
	}

	return nil
}
