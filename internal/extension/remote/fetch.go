package remote

import (
	"archive/tar"
	"cmp"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/TaitoUnited/taito-go/internal/process"
)

var abbreviatedCommit = regexp.MustCompile(`^[0-9a-f]{7,64}$`)

// gitHardening keeps a fetch from running anything from the user's git
// configuration on the fetched files: hooks, the LFS smudge filter, which
// would download more, and fsmonitor. Credential helpers and ssh settings
// stay, so private repositories work as with a plain git clone.
var gitHardening = []string{
	"-c", "core.hooksPath=" + os.DevNull,
	"-c", "core.fsmonitor=false",
	"-c", "filter.lfs.smudge=",
	"-c", "filter.lfs.process=",
	"-c", "filter.lfs.required=false",
}

// gitTool returns the git of the cache, hardened for fetching into files.
// Local repositories are refused unless tests allow file URLs. Without a
// terminal git fails instead of waiting for credentials; with one, it asks
// on the terminal.
func (cache Cache) gitTool(files string) process.Tool {
	git := cache.Git.With(gitHardening...)
	git.Name, git.Directory = cmp.Or(git.Name, "git"), files
	git.Environment = append(slices.Clone(git.Environment), "GIT_LFS_SKIP_SMUDGE=1")

	if !allowFileURLs {
		git = git.With("-c", "protocol.file.allow=never")
	}

	if !cache.Interactive {
		git.Environment = append(git.Environment, "GIT_TERMINAL_PROMPT=0")
	}

	return git
}

// fetchGit fetches the ref of a git source into files and returns the
// commit. A shallow fetch of the ref serves branches, tags and, on hosts
// that allow it, commits; other commits need the history.
func (cache Cache) fetchGit(ctx context.Context, source Source, files string) (string, error) {
	git := cache.gitTool(files)
	run := func(args ...string) (string, error) {
		output, err := git.Output(ctx, args...)

		if stderr := strings.TrimSpace(process.Stderr(err)); stderr != "" {
			err = gitError{message: stderr, err: err}
		}

		return strings.TrimSpace(string(output)), err
	}

	// No template, so that init.templateDir copies nothing in.
	if _, err := run("init", "-q", "--template="); err != nil {
		return "", err
	}

	checkout := "FETCH_HEAD"

	if _, err := run("fetch", "-q", "--depth", "1", "--", source.URL, source.Ref); err != nil {
		if !abbreviatedCommit.MatchString(source.Ref) {
			return "", err
		}

		if _, err := run(
			"fetch", "-q", "--", source.URL, "+refs/heads/*:refs/remotes/origin/*",
			"+refs/tags/*:refs/tags/*",
		); err != nil {
			return "", err
		}

		checkout = source.Ref
	}

	if _, err := run("-c", "advice.detachedHead=false", "checkout", "-q", checkout); err != nil {
		return "", err
	}

	commit, err := run("rev-parse", "HEAD")

	if err != nil {
		return "", err
	}

	return commit, os.RemoveAll(filepath.Join(files, ".git"))
}

// gitError shows the diagnostics of a failed git command, and unwraps to
// its error, so that callers still see an interruption or the exit status.
type gitError struct {
	message string
	err     error
}

func (err gitError) Error() string { return err.message }

func (err gitError) Unwrap() error { return err.err }

// httpsOnly is the client for archives: it follows only https redirects.
var httpsOnly = &http.Client{
	Timeout: 5 * time.Minute,
	CheckRedirect: func(request *http.Request, via []*http.Request) error {
		if request.URL.Scheme != "https" {
			return errors.New("redirect to plain http is not allowed")
		}

		if len(via) >= 10 {
			return errors.New("too many redirects")
		}

		return nil
	},
}

// fetchArchive downloads an archive next to files, verifies its checksum
// and only then extracts it into files.
func (cache Cache) fetchArchive(ctx context.Context, source Source, files string) (string, error) {
	archive, sum, err := cache.download(ctx, source.URL, filepath.Dir(files))

	if err != nil {
		return "", err
	}

	defer os.Remove(archive.Name())
	defer archive.Close()

	if sum != source.Checksum {
		return "", fmt.Errorf(
			"checksum mismatch: the archive has sha256 %s, taito.yaml pins %s",
			sum,
			source.Checksum,
		)
	}

	return source.Checksum, extract(archive, files, cmp.Or(cache.MaxSize, defaultMaxSize))
}

// download downloads an archive over https into a temporary file in
// directory, at most MaxSize bytes, and returns the file, positioned at its
// start, and its sha256. The caller closes and removes the file.
func (cache Cache) download(
	ctx context.Context,
	address, directory string,
) (*os.File, string, error) {
	limit := cmp.Or(cache.MaxSize, defaultMaxSize)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)

	if err != nil {
		return nil, "", err
	}

	response, err := cmp.Or(cache.Client, httpsOnly).Do(request)

	if err != nil {
		return nil, "", err
	}

	defer response.Body.Close()

	if response.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("download: %s", response.Status)
	}

	if response.ContentLength > limit {
		return nil, "", fmt.Errorf("the archive is larger than %d bytes", limit)
	}

	archive, err := os.CreateTemp(directory, ".download-")

	if err != nil {
		return nil, "", err
	}

	fail := func(err error) (*os.File, string, error) {
		return nil, "", errors.Join(err, archive.Close(), os.Remove(archive.Name()))
	}

	hash := sha256.New()
	size, err := io.Copy(io.MultiWriter(archive, hash), io.LimitReader(response.Body, limit+1))

	switch {
	case err != nil:
		return fail(fmt.Errorf("download: %w", err))
	case size > limit:
		return fail(fmt.Errorf("the archive is larger than %d bytes", limit))
	}

	if _, err := archive.Seek(0, io.SeekStart); err != nil {
		return fail(err)
	}

	return archive, hex.EncodeToString(hash.Sum(nil)), nil
}

// extract unpacks a tar.gz into root. It accepts directories, regular
// files and relative symbolic links, never writes through a link, and caps the
// size and number of the files. checkSymlinks then rejects links that
// leave root.
func extract(archive io.Reader, root string, limit int64) error {
	unzipped, err := gzip.NewReader(archive)

	if err != nil {
		return err
	}

	reader := tar.NewReader(unzipped)
	total := int64(0)

	for count := 0; ; count++ {
		header, err := reader.Next()

		if errors.Is(err, io.EOF) {
			return nil
		}

		if err != nil {
			return err
		}

		if count >= maxEntries {
			return fmt.Errorf("the archive has more than %d entries", maxEntries)
		}

		name := path.Clean(strings.TrimPrefix(header.Name, "./"))

		if header.Typeflag == tar.TypeXGlobalHeader || name == "." {
			continue
		}

		if !filepath.IsLocal(filepath.FromSlash(name)) || strings.ContainsRune(name, '\\') {
			return fmt.Errorf("archive entry %q is outside the archive", header.Name)
		}

		target := filepath.Join(root, filepath.FromSlash(name))

		if err := realParent(root, name); err != nil {
			return err
		}

		switch header.Typeflag {
		case tar.TypeDir:
			err = os.MkdirAll(target, 0o755)
		case tar.TypeReg:
			if total += header.Size; total > limit {
				return fmt.Errorf("the archive extracts to more than %d bytes", limit)
			}

			err = writeFile(target, reader, header)
		case tar.TypeSymlink:
			if filepath.IsAbs(header.Linkname) || path.IsAbs(header.Linkname) {
				return absoluteLink(name, header.Linkname)
			}

			if err = os.MkdirAll(filepath.Dir(target), 0o755); err == nil {
				err = os.Symlink(filepath.FromSlash(header.Linkname), target)
			}
		default:
			return fmt.Errorf(
				"archive entry %s: only files, directories and symbolic links are allowed",
				name,
			)
		}

		if err != nil {
			return err
		}
	}
}

// realParent rejects an entry whose parent directories include a symbolic
// link, so that extracting never writes through one.
func realParent(root, name string) error {
	directory := root

	for _, part := range strings.Split(path.Dir(name), "/") {
		if part == "." {
			continue
		}

		directory = filepath.Join(directory, part)

		if info, err := os.Lstat(directory); err == nil && info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("archive entry %s is below a symbolic link", name)
		}
	}

	return nil
}

func writeFile(target string, reader io.Reader, header *tar.Header) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}

	mode := os.FileMode(0o644)

	if header.Mode&0o111 != 0 {
		mode = 0o755
	}

	file, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)

	if err != nil {
		return err
	}

	_, err = io.CopyN(file, reader, header.Size)

	return errors.Join(err, file.Close())
}
