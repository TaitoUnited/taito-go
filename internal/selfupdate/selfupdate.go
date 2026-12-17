// Package selfupdate finds, downloads and checks the releases of Taito Go
// for the upgrade command: what docs/public/install.sh does for a first
// installation.
package selfupdate

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/TaitoUnited/taito-go/internal/cliname"
)

const (
	// Repository is the GitHub repository of the releases.
	Repository = "TaitoUnited/taito-go"
	// DefaultURL is where the releases are downloaded from.
	DefaultURL = "https://github.com/" + Repository
	// defaultAPI lists the releases, previews included.
	defaultAPI = "https://api.github.com/repos/" + Repository + "/releases?per_page=20"
	// URLVariable names another base URL of the releases, for a mirror.
	URLVariable = "TAITO_RELEASE_URL"
	// InstallScript is the command that installs a release.
	InstallScript = "curl -fsSL https://taitounited.github.io/taito-go/install.sh | bash"

	// The largest archive and file that an upgrade accepts: several times
	// what a release has.
	maxArchive = 512 << 20
	maxFile    = 256 << 20
)

// versionPattern matches the versions that release/package accepts.
var versionPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]*$`)

// Installation is a release of Taito Go that was extracted from its
// archive, as install.sh and the installation guide leave it.
type Installation struct {
	// Bundle is the directory of the release, taito-go_VERSION_OS_ARCH,
	// and Root the directory that holds the releases.
	Bundle, Root string
	// Version is the version of the VERSION file of the bundle.
	Version string
}

// Platform is the platform of release archives that this binary runs on,
// such as darwin_arm64.
func Platform() string { return runtime.GOOS + "_" + runtime.GOARCH }

// BundleName is the name of the directory, and without .tar.gz of the
// archive, of a version for this computer.
func BundleName(version string) string {
	return cliname.Command + "_" + version + "_" + Platform()
}

// Installed returns the installation that executable, the path of the
// running binary, belongs to. It fails for a binary that is not in a
// release, such as one built in a source checkout.
func Installed(executable string) (Installation, error) {
	resolved, err := filepath.EvalSymlinks(executable)

	if err != nil {
		return Installation{}, fmt.Errorf("find the installation of %s: %w", cliname.Command, err)
	}

	bundle := filepath.Dir(filepath.Dir(resolved))
	version, err := bundleVersion(bundle)

	if err != nil || filepath.Base(filepath.Dir(resolved)) != "bin" {
		return Installation{}, fmt.Errorf(
			"%s is not in a release of Taito Go, so it cannot upgrade itself: a build of a source "+
				"checkout is upgraded with git pull and make build. To install a release, run: %s",
			resolved, InstallScript,
		)
	}

	return Installation{Bundle: bundle, Root: filepath.Dir(bundle), Version: version}, nil
}

// bundleVersion reads the version of an extracted release, which has a
// VERSION file, an activate script and the binary.
func bundleVersion(bundle string) (string, error) {
	data, err := os.ReadFile(filepath.Join(bundle, "VERSION"))

	if err != nil {
		return "", err
	}

	for _, file := range []string{"activate", filepath.Join("bin", cliname.Command)} {
		if info, err := os.Stat(filepath.Join(bundle, file)); err != nil || info.IsDir() {
			return "", fmt.Errorf("%s has no %s", bundle, file)
		}
	}

	version := strings.TrimSpace(string(data))

	if !versionPattern.MatchString(version) {
		return "", fmt.Errorf("%s names no version", filepath.Join(bundle, "VERSION"))
	}

	return version, nil
}

// Existing returns the bundle of version in the installation root, or ""
// when it has not been downloaded.
func (installation Installation) Existing(version string) string {
	bundle := filepath.Join(installation.Root, BundleName(version))

	if found, err := bundleVersion(bundle); err != nil || found != version {
		return ""
	}

	return bundle
}

// Client downloads releases.
type Client struct {
	// BaseURL is the base URL of the releases; DefaultURL when empty.
	BaseURL string
	// API is the URL that lists the releases; that of GitHub when empty.
	// A BaseURL of a mirror has none.
	API  string
	HTTP *http.Client
}

// NewClient returns the client of the base URL that URLVariable names,
// or of GitHub.
func NewClient() (Client, error) {
	client := Client{BaseURL: DefaultURL, API: defaultAPI}

	if mirror := strings.TrimRight(
		os.Getenv(URLVariable),
		"/",
	); mirror != "" &&
		mirror != DefaultURL {
		address, err := url.Parse(mirror)
		loopback := err == nil &&
			(address.Hostname() == "127.0.0.1" || address.Hostname() == "localhost")

		if err != nil || address.Scheme != "https" && (address.Scheme != "http" || !loopback) {
			return client, fmt.Errorf(
				"%s must start with https://, or http:// on the loopback address, not %s",
				URLVariable, mirror,
			)
		}

		client.BaseURL, client.API = mirror, ""
	}

	return client, nil
}

func (client Client) http() *http.Client {
	if client.HTTP != nil {
		return client.HTTP
	}

	return &http.Client{Timeout: 10 * time.Minute}
}

// get requests a URL of the releases. A redirect to another scheme than
// that of the request is not followed.
func (client Client) get(
	ctx context.Context,
	address string,
	redirect bool,
) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, http.NoBody)

	if err != nil {
		return nil, err
	}

	request.Header.Set("User-Agent", cliname.Command)

	caller := *client.http()
	caller.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		switch {
		case !redirect:
			return http.ErrUseLastResponse
		case next.URL.Scheme != via[0].URL.Scheme:
			return fmt.Errorf(
				"refused a redirect from %s to %s",
				via[0].URL.Scheme,
				next.URL.Scheme,
			)
		case len(via) >= 10:
			return errors.New("stopped after 10 redirects")
		}

		return nil
	}

	return caller.Do(request)
}

// Latest returns the newest version: the latest release, or with preview
// the newest of all, previews included. While there is no release that is
// not a preview, it is the newest preview either way.
func (client Client) Latest(ctx context.Context, preview bool) (string, error) {
	if !preview {
		version, err := client.latestRelease(ctx)

		if err != nil || version != "" {
			return version, err
		}
	}

	if client.API == "" {
		return "", fmt.Errorf(
			"%s has no release that is not a preview, and no list of its previews: name the version",
			client.BaseURL,
		)
	}

	response, err := client.get(ctx, client.API, true)

	if err != nil {
		return "", fmt.Errorf("list the releases of Taito Go: %w", err)
	}

	defer response.Body.Close()

	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf(
			"list the releases of Taito Go: %s answered %s; name the version instead",
			client.API, response.Status,
		)
	}

	var releases []struct {
		Tag   string `json:"tag_name"`
		Draft bool   `json:"draft"`
	}

	if err := json.NewDecoder(io.LimitReader(response.Body, 8<<20)).Decode(&releases); err != nil {
		return "", fmt.Errorf("read the releases of Taito Go: %w", err)
	}

	// The list is newest first.
	for _, release := range releases {
		if version, ok := tagVersion(release.Tag); ok && !release.Draft {
			return version, nil
		}
	}

	return "", errors.New("found no published release of Taito Go")
}

// latestRelease returns the version that /releases/latest redirects to,
// or "" when there is no release that is not a preview.
func (client Client) latestRelease(ctx context.Context) (string, error) {
	address := client.BaseURL + "/releases/latest"
	response, err := client.get(ctx, address, false)

	if err != nil {
		return "", fmt.Errorf("find the latest release of Taito Go: %w", err)
	}

	defer response.Body.Close()

	_, tag, found := strings.Cut(response.Header.Get("Location"), "/releases/tag/")

	if !found {
		// Without a release GitHub redirects to the list, or answers 404.
		if response.StatusCode < 500 {
			return "", nil
		}

		return "", fmt.Errorf(
			"find the latest release of Taito Go: %s answered %s",
			address,
			response.Status,
		)
	}

	version, ok := tagVersion(tag)

	if !ok {
		return "", fmt.Errorf("the latest release has the tag %q, which is not a version", tag)
	}

	return version, nil
}

// tagVersion returns the version of a release tag, such as v1.0.0.
func tagVersion(tag string) (string, bool) {
	version, tagged := strings.CutPrefix(tag, "v")

	return version, tagged && version != "" && version[0] >= '0' && version[0] <= '9' &&
		versionPattern.MatchString(version)
}

// ParseVersion returns the version that a person named, with or without
// the v of its tag.
func ParseVersion(text string) (string, error) {
	version := strings.TrimPrefix(text, "v")

	if !versionPattern.MatchString(version) {
		return "", fmt.Errorf("invalid version: %s", text)
	}

	return version, nil
}

// Download downloads the archive of version for this computer and the
// checksum file of the release, checks the archive against it and extracts
// it into root. It returns the directory of the release. Nothing stays in
// root unless the checksum matches and the archive is a release.
func (client Client) Download(ctx context.Context, version, root string) (string, error) {
	name := BundleName(version)
	asset := name + ".tar.gz"
	sums := cliname.Command + "_" + version + "_SHA256SUMS"
	release := client.BaseURL + "/releases/download/v" + version

	listed, err := client.fetch(ctx, release+"/"+sums, 1<<20)

	if err != nil {
		return "", fmt.Errorf("%w; check that the release %s exists", err, version)
	}

	expected, err := expectedSum(listed, asset)

	if err != nil {
		return "", err
	}

	archive, err := client.fetch(ctx, release+"/"+asset, maxArchive)

	if err != nil {
		return "", err
	}

	sum := sha256.Sum256(archive)

	if actual := hex.EncodeToString(sum[:]); actual != expected {
		return "", fmt.Errorf(
			"checksum mismatch for %s: expected %s, got %s; nothing was installed",
			asset, expected, actual,
		)
	}

	if err := os.MkdirAll(root, 0o755); err != nil { //nolint:gosec // a directory of programs
		return "", err
	}

	scratch, err := os.MkdirTemp(root, ".upgrade.")

	if err != nil {
		return "", err
	}

	defer os.RemoveAll(scratch)

	if err := extract(archive, scratch, name); err != nil {
		return "", fmt.Errorf("extract %s: %w", asset, err)
	}

	if found, err := bundleVersion(filepath.Join(scratch, name)); err != nil || found != version {
		return "", fmt.Errorf("the archive %s is not the release %s of Taito Go", asset, version)
	}

	bundle := filepath.Join(root, name)

	if err := os.Rename(filepath.Join(scratch, name), bundle); err != nil {
		return "", err
	}

	return bundle, nil
}

func (client Client) fetch(ctx context.Context, address string, limit int64) ([]byte, error) {
	response, err := client.get(ctx, address, true)

	if err != nil {
		return nil, fmt.Errorf("download %s: %w", address, err)
	}

	defer response.Body.Close()

	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download %s: the server answered %s", address, response.Status)
	}

	data, err := io.ReadAll(io.LimitReader(response.Body, limit+1))

	if err != nil {
		return nil, fmt.Errorf("download %s: %w", address, err)
	}

	if int64(len(data)) > limit {
		return nil, fmt.Errorf("download %s: it is larger than %d MB", address, limit>>20)
	}

	return data, nil
}

// expectedSum returns the checksum of asset in a SHA256SUMS file, which
// has the lines of sha256sum: a checksum, a space, and the name, which may
// start with "*" (binary mode) or "./".
func expectedSum(sums []byte, asset string) (string, error) {
	found := ""
	scanner := bufio.NewScanner(bytes.NewReader(sums))

	for scanner.Scan() {
		sum, name, ok := strings.Cut(strings.TrimSpace(scanner.Text()), " ")
		name = strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(name), "*"), "./")

		if !ok || name != asset {
			continue
		}

		if found != "" {
			return "", fmt.Errorf("the checksum file lists %s more than once", asset)
		}

		found = sum
	}

	if decoded, err := hex.DecodeString(found); err != nil || len(decoded) != sha256.Size ||
		found != strings.ToLower(found) {
		return "", fmt.Errorf(
			"the checksum file of the release has no SHA-256 checksum for %s",
			asset,
		)
	}

	return found, nil
}

// extract writes the files of a release archive into directory. Every
// entry is a file or a directory under name: an archive with a link, or
// with a path that leaves name, is refused.
func extract(archive []byte, directory, name string) error {
	root, err := os.OpenRoot(directory)

	if err != nil {
		return err
	}

	defer root.Close()

	unzipped, err := gzip.NewReader(bytes.NewReader(archive))

	if err != nil {
		return err
	}

	reader := tar.NewReader(unzipped)

	for {
		header, err := reader.Next()

		if errors.Is(err, io.EOF) {
			return nil
		}

		if err != nil {
			return err
		}

		entry := path.Clean(header.Name)

		if entry != name && !strings.HasPrefix(entry, name+"/") || !filepath.IsLocal(entry) {
			return fmt.Errorf("the entry %q is outside %s", header.Name, name)
		}

		target := filepath.FromSlash(entry)

		switch header.Typeflag {
		case tar.TypeDir:
			if err := root.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if header.Size > maxFile {
				return fmt.Errorf("the entry %q is larger than %d MB", header.Name, maxFile>>20)
			}

			if err := root.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}

			mode := os.FileMode(0o644)

			if header.FileInfo().Mode()&0o111 != 0 {
				mode = 0o755
			}

			file, err := root.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)

			if err != nil {
				return err
			}

			_, err = io.Copy(file, io.LimitReader(reader, maxFile))

			if err := errors.Join(err, file.Close()); err != nil {
				return err
			}
		default:
			return fmt.Errorf("the entry %q is not a file or a directory", header.Name)
		}
	}
}
