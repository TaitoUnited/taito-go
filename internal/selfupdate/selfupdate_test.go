package selfupdate

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type entry struct {
	name, content string
	mode          int64
	kind          byte
}

// archive returns a release archive with the entries.
func archive(t *testing.T, entries []entry) []byte {
	t.Helper()

	var data bytes.Buffer

	zipped := gzip.NewWriter(&data)
	writer := tar.NewWriter(zipped)

	for _, file := range entries {
		header := &tar.Header{
			Name: file.name, Mode: file.mode, Size: int64(len(file.content)), Typeflag: file.kind,
		}

		if file.kind == tar.TypeSymlink {
			header.Linkname, header.Size = file.content, 0
		}

		if err := writer.WriteHeader(header); err != nil {
			t.Fatal(err)
		}

		if header.Size > 0 {
			if _, err := writer.Write([]byte(file.content)); err != nil {
				t.Fatal(err)
			}
		}
	}

	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	if err := zipped.Close(); err != nil {
		t.Fatal(err)
	}

	return data.Bytes()
}

// release returns the entries of the release of version for this computer.
func release(version string) []entry {
	name := BundleName(version)

	return []entry{
		{name + "/", "", 0o755, tar.TypeDir},
		{name + "/VERSION", version + "\n", 0o644, tar.TypeReg},
		{name + "/activate", "#!/bin/sh\n", 0o755, tar.TypeReg},
		{name + "/bin/", "", 0o755, tar.TypeDir},
		{name + "/bin/taito-go", "binary", 0o755, tar.TypeReg},
	}
}

// server serves the releases: the archive of each version, its checksum
// file, the redirect of /releases/latest and the list of the API.
func server(t *testing.T, latest string, list string, archives map[string][]byte) Client {
	t.Helper()

	mux := http.NewServeMux()

	for version, data := range archives {
		sum := sha256.Sum256(data)
		asset := BundleName(version) + ".tar.gz"
		base := "/releases/download/v" + version + "/"

		mux.HandleFunc(base+asset, func(writer http.ResponseWriter, _ *http.Request) {
			_, _ = writer.Write(data)
		})
		mux.HandleFunc(base+"taito-go_"+version+"_SHA256SUMS",
			func(writer http.ResponseWriter, _ *http.Request) {
				_, _ = writer.Write([]byte(hex.EncodeToString(sum[:]) + "  " + asset + "\n"))
			})
	}

	mux.HandleFunc("/releases/latest", func(writer http.ResponseWriter, request *http.Request) {
		target := "/releases"

		if latest != "" {
			target = "/releases/tag/v" + latest
		}

		http.Redirect(writer, request, target, http.StatusFound)
	})
	mux.HandleFunc("/api", func(writer http.ResponseWriter, _ *http.Request) {
		_, _ = writer.Write([]byte(list))
	})

	listener := httptest.NewServer(mux)
	t.Cleanup(listener.Close)

	return Client{BaseURL: listener.URL, API: listener.URL + "/api"}
}

func TestLatest(t *testing.T) {
	list := `[{"tag_name":"v2.0.0-preview.1","draft":true},{"tag_name":"v1.1.0-preview.2"},` +
		`{"tag_name":"v1.0.0"}]`

	for name, test := range map[string]struct {
		latest  string
		preview bool
		want    string
	}{
		"the latest release":                           {"1.0.0", false, "1.0.0"},
		"the newest preview on request":                {"1.0.0", true, "1.1.0-preview.2"},
		"the newest preview while there is no release": {"", false, "1.1.0-preview.2"},
	} {
		client := server(t, test.latest, list, nil)

		if got, err := client.Latest(t.Context(), test.preview); err != nil || got != test.want {
			t.Errorf("%s: %q, %v", name, got, err)
		}
	}

	// A mirror has no list of previews.
	client := server(t, "", list, nil)
	client.API = ""

	if _, err := client.Latest(t.Context(), false); err == nil ||
		!strings.Contains(err.Error(), "name the version") {
		t.Errorf("mirror without a release: %v", err)
	}
}

func TestDownload(t *testing.T) {
	client := server(t, "", "", map[string][]byte{"1.2.3": archive(t, release("1.2.3"))})
	root := filepath.Join(t.TempDir(), "releases")

	bundle, err := client.Download(t.Context(), "1.2.3", root)

	if err != nil {
		t.Fatal(err)
	}

	if bundle != filepath.Join(root, BundleName("1.2.3")) {
		t.Errorf("bundle %s", bundle)
	}

	if info, err := os.Stat(filepath.Join(bundle, "bin", "taito-go")); err != nil ||
		info.Mode().Perm() != 0o755 {
		t.Errorf("binary: %v, %v", info, err)
	}

	installation, err := Installed(filepath.Join(bundle, "bin", "taito-go"))

	resolved, _ := filepath.EvalSymlinks(bundle)

	if err != nil || installation.Version != "1.2.3" ||
		installation.Existing("1.2.3") != resolved ||
		installation.Existing("9.9.9") != "" {
		t.Errorf("installation %+v, %v", installation, err)
	}

	if _, err := client.Download(t.Context(), "9.9.9", root); err == nil ||
		!strings.Contains(err.Error(), "check that the release 9.9.9 exists") {
		t.Errorf("a release that does not exist: %v", err)
	}
}

// Nothing stays in the directory of the releases unless the archive has
// the checksum of the release and holds a release and nothing else.
func TestDownloadRefusesWhatIsNotTheRelease(t *testing.T) {
	name := BundleName("1.2.3")

	for title, test := range map[string]struct {
		entries []entry
		want    string
	}{
		"a path outside the release": {
			append(release("1.2.3"), entry{name + "/../evil", "x", 0o644, tar.TypeReg}), "is outside",
		},
		"another directory": {
			append(release("1.2.3"), entry{"other/file", "x", 0o644, tar.TypeReg}), "is outside",
		},
		"a link": {
			append(release("1.2.3"), entry{name + "/link", "/etc/passwd", 0o777, tar.TypeSymlink}),
			"is not a file or a directory",
		},
		"another version": {release("1.2.4"), "is outside"},
	} {
		client := server(t, "", "", map[string][]byte{"1.2.3": archive(t, test.entries)})
		root := t.TempDir()

		if _, err := client.Download(t.Context(), "1.2.3", root); err == nil ||
			!strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: %v", title, err)
		}

		if left, _ := os.ReadDir(root); len(left) != 0 {
			t.Errorf("%s: left %v", title, left)
		}
	}

	// An archive that is not the one of the checksum file.
	client := server(t, "", "", map[string][]byte{"1.2.3": archive(t, release("1.2.3"))})
	swapped := &http.Client{
		Transport: roundTrip(func(request *http.Request) (*http.Response, error) {
			response, err := http.DefaultTransport.RoundTrip(request)

			if err == nil && strings.HasSuffix(request.URL.Path, ".tar.gz") {
				response.Body = readCloser{strings.NewReader("tampered")}
			}

			return response, err
		}),
	}
	client.HTTP = swapped
	root := t.TempDir()

	if _, err := client.Download(t.Context(), "1.2.3", root); err == nil ||
		!strings.Contains(err.Error(), "checksum mismatch") {
		t.Errorf("a tampered archive: %v", err)
	}

	if left, _ := os.ReadDir(root); len(left) != 0 {
		t.Errorf("a tampered archive left %v", left)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (call roundTrip) RoundTrip(
	request *http.Request,
) (*http.Response, error) {
	return call(request)
}

type readCloser struct{ *strings.Reader }

func (readCloser) Close() error { return nil }

func TestInstalledRefusesASourceBuild(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "bin", "taito-go")

	if err := os.MkdirAll(filepath.Dir(binary), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(binary, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}

	if _, err := Installed(
		binary,
	); err == nil ||
		!strings.Contains(err.Error(), "git pull and make build") {
		t.Errorf("error %v", err)
	}
}

func TestNewClientAcceptsOnlySafeMirrors(t *testing.T) {
	for address, ok := range map[string]bool{
		"":                              true,
		"https://mirror.example.com/x/": true,
		"http://127.0.0.1:8080":         true,
		"http://mirror.example.com":     false,
		"file:///tmp/releases":          false,
	} {
		t.Setenv(URLVariable, address)

		client, err := NewClient()

		if (err == nil) != ok {
			t.Errorf("%q: %v", address, err)
		}

		if ok && address != "" &&
			(client.BaseURL != strings.TrimRight(address, "/") || client.API != "") {
			t.Errorf("%q: client %+v", address, client)
		}
	}
}

func TestParseVersion(t *testing.T) {
	if version, err := ParseVersion(
		"v1.0.0-preview.4",
	); err != nil ||
		version != "1.0.0-preview.4" {
		t.Errorf("%q, %v", version, err)
	}

	if _, err := ParseVersion("../x"); err == nil {
		t.Error("accepted a path")
	}
}
