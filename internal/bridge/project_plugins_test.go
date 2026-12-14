package bridge

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/extension/remote"
)

// The runtime plans with a remote plugin from the cache, without the
// network once it is fetched.
func TestProjectPluginsFromCache(t *testing.T) {
	home, project := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("TAITO_HOME", "")

	manifest := "version: 2\nname: acme\nhooks:\n  - run: [./audit]\n"

	var buffer bytes.Buffer

	zipped := gzip.NewWriter(&buffer)
	writer := tar.NewWriter(zipped)
	_ = writer.WriteHeader(
		&tar.Header{
			Name:     "taito-plugin.yaml",
			Mode:     0o644,
			Size:     int64(len(manifest)),
			Typeflag: tar.TypeReg,
		},
	)
	_, _ = writer.Write([]byte(manifest))
	_ = writer.Close()
	_ = zipped.Close()

	server := httptest.NewTLSServer(
		http.HandlerFunc(
			func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(buffer.Bytes()) },
		),
	)
	sum := sha256.Sum256(buffer.Bytes())
	raw := server.URL + "/acme.tar.gz#sha256=" + hex.EncodeToString(sum[:])

	if err := os.WriteFile(
		filepath.Join(project, "taito.yaml"),
		[]byte("version: 1\nplugins: ["+raw+"]\n"),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	source, err := remote.Parse(raw)

	if err != nil {
		t.Fatal(err)
	}

	cache := remote.Cache{Dir: filepath.Join(home, ".taito", "plugins"), Client: server.Client()}

	if _, err := cache.Fetch(context.Background(), source, false); err != nil {
		t.Fatal(err)
	}

	server.Close()

	plugins, err := projectPlugins(project, "")

	if err != nil || len(plugins) != 1 ||
		!strings.Contains(plugins[0].Manifest, filepath.Join(".taito", "plugins", source.Key())) {
		t.Fatalf("projectPlugins = %+v, %v", plugins, err)
	}

	plan, err := discoverChain("env-apply", "", nil, []string{""}, []string{plugins[0].Manifest})

	if err != nil || len(plan.entries) != 1 || plan.entries[0].Plugin != "acme" {
		t.Fatalf("discoverChain = %+v, %v", plan.entries, err)
	}
}
