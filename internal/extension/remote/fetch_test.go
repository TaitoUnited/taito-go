package remote

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/TaitoUnited/taito-cli/internal/process"
)

const manifest = "version: 2\nname: vault\n"

// gitRepository creates a bare repository with a plugin under vault/,
// tagged v1 on branch main, and returns its URL and a function that
// commits a change to main.
func gitRepository(t *testing.T) (string, func() string) {
	t.Helper()

	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}

	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")

	allowFileURLs = true

	t.Cleanup(func() { allowFileURLs = false })

	root := t.TempDir()
	bare, work := filepath.Join(root, "plugins.git"), filepath.Join(root, "work")
	git := func(dir string, args ...string) string { return runGit(t, dir, args...) }

	git(root, "init", "-q", "--bare", "-b", "main", bare)
	git(root, "init", "-q", "-b", "main", work)
	writeFiles(t, work, map[string]string{"vault/taito-plugin.yaml": manifest})
	git(work, "add", ".")
	git(work, "commit", "-q", "-m", "first")
	git(work, "tag", "v1")
	git(work, "push", "-q", bare, "main", "v1")

	return "git+file://" + filepath.ToSlash(bare), func() string {
		writeFiles(t, work, map[string]string{"vault/README": "next"})
		git(work, "add", ".")
		git(work, "commit", "-q", "-m", "next")
		git(work, "push", "-q", bare, "main")

		return git(work, "rev-parse", "HEAD")
	}
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()

	args = append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)
	output, err := process.Tool{Name: "git"}.Output(context.Background(), args...)

	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, process.Stderr(err))
	}

	return strings.TrimSpace(string(output))
}

// commitAll commits the work tree of the repository that gitRepository
// returned to main and pushes it.
func commitAll(t *testing.T, repository string) {
	t.Helper()

	bare := strings.TrimPrefix(repository, "git+file://")
	work := filepath.Join(filepath.Dir(bare), "work")
	runGit(t, work, "add", ".")
	runGit(t, work, "commit", "-q", "-m", "change")
	runGit(t, work, "push", "-q", bare, "main")
}

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()

	for name, content := range files {
		path := filepath.Join(root, name)

		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func mustParse(t *testing.T, raw string) Source {
	t.Helper()

	source, err := Parse(raw)

	if err != nil {
		t.Fatal(err)
	}

	return source
}

func TestFetchGit(t *testing.T) {
	repository, commit := gitRepository(t)
	ctx := context.Background()
	var notes bytes.Buffer

	cache := Cache{Dir: t.TempDir(), Notes: &notes}
	tag := mustParse(t, repository+"#v1:vault")

	if _, err := cache.Manifest(ctx, tag, false); !errors.Is(err, ErrNotFetched) {
		t.Fatalf("Manifest without fetching = %v; want ErrNotFetched", err)
	}

	path, err := cache.Manifest(ctx, tag, true)

	if err != nil {
		t.Fatal(err)
	}

	if data, _ := os.ReadFile(path); string(data) != manifest {
		t.Errorf("manifest %s = %q", path, data)
	}

	if want := "Fetching plugin plugins from " + tag.URL + "@v1\n"; notes.String() != want {
		t.Errorf("notes = %q; want %q", notes.String(), want)
	}

	entry, err := cache.Lookup(tag)

	if err != nil || len(entry.Commit) != 40 || entry.Pin != "v1" {
		t.Errorf("Lookup = %+v, %v", entry, err)
	}

	if _, err := os.Stat(filepath.Join(entry.Dir, ".git")); !os.IsNotExist(err) {
		t.Errorf("the cache keeps .git: %v", err)
	}

	// A branch stays at its fetched commit until an update.
	branch := mustParse(t, repository+"#main:vault")
	first, err := cache.Fetch(ctx, branch, false)

	if err != nil || first.Commit != entry.Commit {
		t.Fatalf("Fetch main = %+v, %v; want commit %s", first, err, entry.Commit)
	}

	next := commit()

	if again, _ := cache.Fetch(ctx, branch, false); again.Commit != first.Commit {
		t.Errorf("Fetch without update moved main to %s", again.Commit)
	}

	if updated, err := cache.Fetch(ctx, branch, true); err != nil || updated.Commit != next {
		t.Errorf("Fetch with update = %+v, %v; want commit %s", updated, err, next)
	}

	// Commits work in full and abbreviated.
	for _, ref := range []string{next, next[:10]} {
		fetched, err := cache.Fetch(ctx, mustParse(t, repository+"#"+ref), false)

		if err != nil || fetched.Commit != next {
			t.Errorf("Fetch %s = %+v, %v", ref, fetched, err)
		}
	}

	// An update leaves a full commit alone, but resolves an abbreviated one.
	notes.Reset()

	if pinned, err := cache.Fetch(ctx, mustParse(t, repository+"#"+next), true); err != nil || pinned.Commit != next || notes.Len() != 0 {
		t.Errorf("Fetch of a full commit with update = %+v, %v, notes %q", pinned, err, notes.String())
	}

	if _, err := cache.Fetch(ctx, mustParse(t, repository+"#"+next[:10]), true); err != nil || notes.Len() == 0 {
		t.Errorf("Fetch of an abbreviated commit with update = %v, notes %q", err, notes.String())
	}

	if _, err := cache.Fetch(ctx, mustParse(t, repository+"#missing"), false); err == nil ||
		!strings.Contains(err.Error(), "fetch plugin") {
		t.Errorf("Fetch of a missing ref = %v", err)
	}

	if _, err := cache.Manifest(ctx, mustParse(t, repository+"#v1:other"), false); err == nil ||
		!strings.Contains(err.Error(), "has no other") {
		t.Errorf("Manifest of a missing SUBDIR = %v", err)
	}

	// Offline: the cache serves the tag without the repository.
	if err := os.RemoveAll(strings.TrimPrefix(repository, "git+file://")); err != nil {
		t.Fatal(err)
	}

	notes.Reset()

	if cached, err := cache.Manifest(ctx, tag, true); err != nil || cached != path || notes.Len() != 0 {
		t.Errorf("Manifest offline = %q, %v, notes %q", cached, err, notes.String())
	}
}

type entry struct {
	name, link string
	kind       byte
	content    string
}

func tarball(t *testing.T, entries ...entry) ([]byte, string) {
	t.Helper()

	var buffer bytes.Buffer

	zipped := gzip.NewWriter(&buffer)
	writer := tar.NewWriter(zipped)

	for _, item := range entries {
		header := &tar.Header{Name: item.name, Linkname: item.link, Typeflag: item.kind, Mode: 0o644, Size: int64(len(item.content))}

		if item.kind != tar.TypeReg {
			header.Size = 0
		}

		if err := writer.WriteHeader(header); err != nil {
			t.Fatal(err)
		}

		if _, err := writer.Write([]byte(item.content)); err != nil && item.kind == tar.TypeReg {
			t.Fatal(err)
		}
	}

	if err := errors.Join(writer.Close(), zipped.Close()); err != nil {
		t.Fatal(err)
	}

	sum := sha256.Sum256(buffer.Bytes())

	return buffer.Bytes(), hex.EncodeToString(sum[:])
}

func serve(t *testing.T, data []byte) *httptest.Server {
	t.Helper()

	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(data)
	}))
	t.Cleanup(server.Close)

	return server
}

func TestFetchArchive(t *testing.T) {
	data, sum := tarball(t,
		entry{name: "vault-1.0/", kind: tar.TypeDir},
		entry{name: "vault-1.0/taito-plugin.yaml", kind: tar.TypeReg, content: manifest},
		entry{name: "vault-1.0/bin/step", kind: tar.TypeReg, content: "#!/bin/sh\n"},
		entry{name: "vault-1.0/current", kind: tar.TypeSymlink, link: "bin/step"},
	)
	server := serve(t, data)
	var notes bytes.Buffer

	cache := Cache{Dir: t.TempDir(), Client: server.Client(), Notes: &notes}
	source := mustParse(t, server.URL+"/vault-1.0.tar.gz#sha256="+sum)
	path, err := cache.Manifest(context.Background(), source, true)

	if err != nil {
		t.Fatal(err)
	}

	if data, _ := os.ReadFile(path); string(data) != manifest || filepath.Base(filepath.Dir(path)) != "vault-1.0" {
		t.Errorf("manifest %s = %q", path, data)
	}

	if entry, err := cache.Lookup(source); err != nil || entry.Checksum != sum {
		t.Errorf("Lookup = %+v, %v", entry, err)
	}

	if !strings.Contains(notes.String(), "Fetching plugin vault-1.0 from "+server.URL) {
		t.Errorf("notes = %q", notes.String())
	}
}

func TestFetchArchiveRejects(t *testing.T) {
	plugin := entry{name: "taito-plugin.yaml", kind: tar.TypeReg, content: manifest}

	for name, test := range map[string]struct {
		entries []entry
		want    string
		maxSize int64
		pin     string
	}{
		"checksum":  {entries: []entry{plugin}, pin: checksum, want: "checksum mismatch"},
		"traversal": {entries: []entry{plugin, {name: "../evil", kind: tar.TypeReg, content: "x"}}, want: "outside the archive"},
		"absolute":  {entries: []entry{{name: "/etc/evil", kind: tar.TypeReg, content: "x"}}, want: "outside the archive"},
		"symlink":   {entries: []entry{plugin, {name: "escape", kind: tar.TypeSymlink, link: "../../outside"}}, want: "points outside"},
		"absolute symlink": {entries: []entry{plugin, {name: "escape", kind: tar.TypeSymlink, link: "/etc"}},
			want: "symbolic link escape points to the absolute path /etc"},
		"through symlink": {entries: []entry{plugin, {name: "here", kind: tar.TypeSymlink, link: "."},
			{name: "here/up", kind: tar.TypeSymlink, link: ".."}}, want: "below a symbolic link"},
		"device":    {entries: []entry{plugin, {name: "tty", kind: tar.TypeChar}}, want: "only files, directories"},
		"hard link": {entries: []entry{plugin, {name: "link", kind: tar.TypeLink, link: "/etc/passwd"}}, want: "only files, directories"},
		"oversize":  {entries: []entry{plugin, {name: "big", kind: tar.TypeReg, content: noise(4096)}}, maxSize: 1024, want: "larger than 1024"},
		"extracted size": {entries: []entry{plugin, {name: "big", kind: tar.TypeReg, content: strings.Repeat("x", 1<<16)}},
			maxSize: 4096, want: "extracts to more than 4096"},
	} {
		t.Run(name, func(t *testing.T) {
			data, sum := tarball(t, test.entries...)
			server := serve(t, data)
			cache := Cache{Dir: t.TempDir(), Client: server.Client(), MaxSize: test.maxSize}
			source := mustParse(t, server.URL+"/vault.tar.gz#sha256="+cmpOr(test.pin, sum))
			_, err := cache.Fetch(context.Background(), source, false)

			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("Fetch = %v; want an error with %q", err, test.want)
			}

			if items, _ := os.ReadDir(filepath.Join(cache.Dir, source.Key())); len(items) != 0 {
				t.Errorf("the cache keeps %v", items)
			}
		})
	}
}

// noise is content that gzip does not compress.
func noise(size int) string {
	random := rand.New(rand.NewPCG(1, 2))
	data := make([]byte, size)

	for index := range data {
		data[index] = byte(random.Uint32())
	}

	return string(data)
}

func cmpOr(value, fallback string) string {
	if value != "" {
		return value
	}

	return fallback
}

func TestConcurrentFetch(t *testing.T) {
	data, sum := tarball(t, entry{name: "taito-plugin.yaml", kind: tar.TypeReg, content: manifest})
	server := serve(t, data)
	cache := Cache{Dir: t.TempDir(), Client: server.Client()}
	source := mustParse(t, server.URL+"/vault.tar.gz#sha256="+sum)

	var group sync.WaitGroup

	paths := make([]string, 8)
	errs := make([]error, 8)

	for index := range paths {
		group.Go(func() {
			// Updates replace the entry while others install it.
			entry, err := cache.Fetch(context.Background(), source, index%2 == 0)

			if err == nil {
				paths[index], err = entry.Manifest(source)
			}

			errs[index] = err
		})
	}

	group.Wait()

	for index, err := range errs {
		if err != nil {
			t.Errorf("fetch %d: %v", index, err)
		}
	}

	items, _ := os.ReadDir(cache.Dir)

	if len(items) != 1 || items[0].Name() != source.Key() {
		t.Errorf("cache = %v; want only %s", items, source.Key())
	}

	if path, err := cache.Manifest(context.Background(), source, false); err != nil || filepath.Base(path) != "taito-plugin.yaml" {
		t.Errorf("Manifest = %q, %v", path, err)
	}
}

// TestFetchGitRunsNothing checks that a fetch runs neither the hooks of the
// user's core.hooksPath nor the LFS smudge filter of their global
// configuration, which a plain clone runs.
func TestFetchGitRunsNothing(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the hook is a shell script")
	}

	repository, _ := gitRepository(t)
	writeFiles(t, filepath.Join(filepath.Dir(strings.TrimPrefix(repository, "git+file://")), "work"), map[string]string{
		".gitattributes": "vault/README filter=lfs\n",
		"vault/README":   "content\n",
	})
	commitAll(t, repository)

	home := t.TempDir()
	hooks, marks := filepath.Join(home, "hooks"), filepath.Join(home, "marks")
	writeFiles(t, home, map[string]string{
		"hooks/post-checkout": "#!/bin/sh\ntouch " + marks + "/hook\n",
		"marks/.keep":         "",
		".gitconfig": "[core]\n\thooksPath = " + hooks + "\n" +
			"[filter \"lfs\"]\n\tsmudge = sh -c 'touch " + marks + "/lfs && cat'\n\trequired = true\n",
	})

	if err := os.Chmod(filepath.Join(hooks, "post-checkout"), 0o755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "xdg"))
	t.Setenv("GIT_CONFIG_GLOBAL", "")
	os.Unsetenv("GIT_CONFIG_GLOBAL")

	// The configuration works: a plain clone runs both.
	runGit(t, home, "clone", "-q", strings.TrimPrefix(repository, "git+"), filepath.Join(home, "clone"))

	for _, mark := range []string{"hook", "lfs"} {
		if err := os.Remove(filepath.Join(marks, mark)); err != nil {
			t.Fatalf("a plain clone did not run the %s: %v", mark, err)
		}
	}

	cache := Cache{Dir: t.TempDir()}
	entry, err := cache.Fetch(context.Background(), mustParse(t, repository+"#main:vault"), false)

	if err != nil {
		t.Fatal(err)
	}

	if items, _ := os.ReadDir(marks); len(items) != 1 {
		t.Errorf("the fetch ran %v", items)
	}

	if data, _ := os.ReadFile(filepath.Join(entry.Dir, "vault", "README")); string(data) != "content\n" {
		t.Errorf("README = %q", data)
	}
}

func TestFetchGitRejectsAbsoluteSymlinks(t *testing.T) {
	repository, _ := gitRepository(t)
	work := filepath.Join(filepath.Dir(strings.TrimPrefix(repository, "git+file://")), "work")

	if err := os.Symlink(work, filepath.Join(work, "vault", "absolute")); err != nil {
		t.Fatal(err)
	}

	if err := os.Symlink("taito-plugin.yaml", filepath.Join(work, "vault", "relative")); err != nil {
		t.Fatal(err)
	}

	commitAll(t, repository)

	_, err := Cache{Dir: t.TempDir()}.Fetch(context.Background(), mustParse(t, repository+"#main:vault"), false)

	if want := "symbolic link vault/absolute points to the absolute path " + work; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("Fetch = %v; want an error with %q", err, want)
	}
}

func TestGitTool(t *testing.T) {
	batch := Cache{}.gitTool("files")
	interactive := Cache{Interactive: true}.gitTool("files")

	if !slices.Contains(batch.Args, "protocol.file.allow=never") || !slices.Contains(batch.Args, "core.hooksPath="+os.DevNull) {
		t.Errorf("args = %q", batch.Args)
	}

	if !slices.Contains(batch.Environment, "GIT_TERMINAL_PROMPT=0") || !slices.Contains(batch.Environment, "GIT_LFS_SKIP_SMUDGE=1") {
		t.Errorf("environment = %q", batch.Environment)
	}

	if slices.Contains(interactive.Environment, "GIT_TERMINAL_PROMPT=0") {
		t.Error("an interactive fetch cannot prompt for credentials")
	}
}
