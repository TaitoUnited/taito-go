// Package remote fetches the plugins of taito.yaml that come from git
// repositories and tar.gz archives into a cache in the taito home.
package remote

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strings"
)

// Kind tells how a plugin source is fetched.
type Kind int

const (
	// Local is a manifest path relative to the project.
	Local Kind = iota
	// Git is a repository fetched with git at a pinned ref.
	Git
	// Archive is a tar.gz archive pinned by its sha256 checksum.
	Archive
)

// The expected forms, shown when a remote source is not pinned.
const (
	gitForm     = "git+https://HOST/ORG/REPO.git#REF[:SUBDIR] or git+ssh://USER@HOST/ORG/REPO.git#REF[:SUBDIR]"
	archiveForm = "https://HOST/PATH.tar.gz#sha256=HEX[:SUBDIR]"
)

// Source is a parsed plugin source of taito.yaml.
type Source struct {
	// Raw is the source as written.
	Raw  string
	Kind Kind
	// URL is the repository without git+ or the archive, without the
	// fragment.
	URL string
	// Ref is the tag, branch or commit of a git source.
	Ref string
	// Checksum is the hex sha256 of an archive.
	Checksum string
	// Subdir is the manifest file or its directory in the fetched tree.
	Subdir string
}

// allowFileURLs lets tests fetch git+file:// repositories.
var allowFileURLs = false

var (
	refPattern      = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._/+-]*$`)
	checksumPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
	// commitPattern matches a full SHA-1 or SHA-256 commit.
	commitPattern = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)
)

// IsRemote reports whether raw is written as a remote source, so that a
// malformed remote source is not mistaken for a local path.
func IsRemote(raw string) bool {
	return strings.HasPrefix(raw, "git+") || strings.HasPrefix(raw, "git@") ||
		strings.Contains(raw, "://")
}

// Parse parses a plugin source. Remote sources must be pinned: git ones to
// a ref, archives to a checksum.
func Parse(raw string) (Source, error) {
	if !IsRemote(raw) {
		return Source{Raw: raw, Kind: Local}, nil
	}

	address, fragment, _ := strings.Cut(raw, "#")
	source := Source{Raw: raw}

	switch {
	case strings.HasPrefix(raw, "git@"):
		return Source{}, fmt.Errorf("plugin source %q: write git sources as %s", raw, gitForm)
	case strings.HasPrefix(address, "git+"):
		source.Kind, source.URL = Git, strings.TrimPrefix(address, "git+")
		return source, source.parseGit(fragment)
	case strings.HasPrefix(address, "http://"):
		return Source{}, fmt.Errorf(
			"plugin source %q: plain http is not allowed; use %s",
			raw,
			archiveForm,
		)
	case strings.HasPrefix(address, "https://") && (strings.HasSuffix(address, ".tar.gz") || strings.HasSuffix(address, ".tgz")):
		source.Kind, source.URL = Archive, address
		return source, source.parseArchive(fragment)
	default:
		return Source{}, fmt.Errorf(
			"plugin source %q: use a local path, %s, or %s",
			raw,
			gitForm,
			archiveForm,
		)
	}
}

func (source *Source) parseGit(fragment string) error {
	parsed, err := url.Parse(source.URL)

	switch {
	case err != nil:
		return fmt.Errorf("plugin source %q: %w", source.Raw, err)
	case parsed.Scheme != "https" && parsed.Scheme != "ssh" && (!allowFileURLs || parsed.Scheme != "file"):
		return fmt.Errorf("plugin source %q: use %s", source.Raw, gitForm)
	case parsed.Scheme != "file" && parsed.Host == "":
		return fmt.Errorf("plugin source %q: the repository URL has no host", source.Raw)
	}

	// An ssh source names its user, such as git@; any other user, or a
	// password, would be a credential.
	if _, password := parsed.User.Password(); password ||
		(parsed.User != nil && parsed.Scheme != "ssh") {
		return fmt.Errorf(
			"plugin source %q: do not put credentials in taito.yaml; git uses your credential helper or ssh agent",
			source.Raw,
		)
	}

	source.Ref, source.Subdir, _ = strings.Cut(fragment, ":")

	if source.Ref == "" {
		return fmt.Errorf("plugin source %q: pin a tag, branch or commit: %s", source.Raw, gitForm)
	}

	if !refPattern.MatchString(source.Ref) || strings.Contains(source.Ref, "..") {
		return fmt.Errorf("plugin source %q: invalid ref %q", source.Raw, source.Ref)
	}

	return source.checkSubdir()
}

func (source *Source) parseArchive(fragment string) error {
	parsed, err := url.Parse(source.URL)

	switch {
	case err != nil:
		return fmt.Errorf("plugin source %q: %w", source.Raw, err)
	case parsed.Host == "":
		return fmt.Errorf("plugin source %q: the archive URL has no host", source.Raw)
	case parsed.User != nil:
		return fmt.Errorf("plugin source %q: do not put credentials in taito.yaml", source.Raw)
	}

	pin, subdir, _ := strings.Cut(fragment, ":")
	checksum, found := strings.CutPrefix(pin, "sha256=")
	source.Checksum, source.Subdir = strings.ToLower(checksum), subdir

	if !found || !checksumPattern.MatchString(source.Checksum) {
		return fmt.Errorf(
			"plugin source %q: pin the archive with its sha256 checksum: %s",
			source.Raw,
			archiveForm,
		)
	}

	return source.checkSubdir()
}

func (source *Source) checkSubdir() error {
	if source.Subdir == "" {
		return nil
	}

	clean := path.Clean(source.Subdir)

	if path.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, "../") ||
		strings.ContainsRune(clean, 0) {
		return fmt.Errorf(
			"plugin source %q: SUBDIR must be a path inside the fetched files",
			source.Raw,
		)
	}

	source.Subdir = clean

	return nil
}

// Remote reports whether the source is fetched.
func (source Source) Remote() bool { return source.Kind != Local }

// Pin is the ref of a git source, or the checksum of an archive.
func (source Source) Pin() string {
	if source.Kind == Archive {
		return "sha256=" + source.Checksum
	}

	return source.Ref
}

// Immutable reports whether the pin cannot change what it fetches: a full
// commit or a checksum. Tags, branches and abbreviated commits, which may
// become ambiguous, are resolved again by an update.
func (source Source) Immutable() bool {
	return source.Kind == Archive || commitPattern.MatchString(source.Ref)
}

// String is the source without its subdirectory, as fetching notes show it.
func (source Source) String() string {
	return source.URL + "@" + source.Pin()
}

// Name is the base name of the repository or archive, for notes and cache
// entries.
func (source Source) Name() string {
	name := path.Base(source.URL)

	for _, suffix := range []string{".git", ".tar.gz", ".tgz"} {
		name = strings.TrimSuffix(name, suffix)
	}

	name = strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' ||
			r == '_' ||
			r == '.' {
			return r
		}

		return '-'
	}, name)

	return cmp.Or(strings.TrimLeft(name, ".-"), "plugin")
}

// Key names the cache entry of the source: its name and a hash of the URL
// and the pin. Sources that differ only by SUBDIR share the entry.
func (source Source) Key() string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d\n%s\n%s", source.Kind, source.URL, source.Pin())))
	return source.Name() + "-" + hex.EncodeToString(sum[:8])
}

// ErrNotFetched is returned for a source that is not in the cache.
var ErrNotFetched = errors.New("plugin is not fetched")
