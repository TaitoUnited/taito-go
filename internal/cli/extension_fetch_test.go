package cli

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
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

// servePlugin serves a tar.gz with a plugin manifest and returns its
// source.
func servePlugin(t *testing.T, manifest string) (string, *http.Client) {
	t.Helper()

	var buffer bytes.Buffer

	zipped := gzip.NewWriter(&buffer)
	writer := tar.NewWriter(zipped)

	header := &tar.Header{
		Name:     "acme/taito-plugin.yaml",
		Mode:     0o644,
		Size:     int64(len(manifest)),
		Typeflag: tar.TypeReg,
	}

	if err := writer.WriteHeader(header); err != nil {
		t.Fatal(err)
	}

	if _, err := writer.Write([]byte(manifest)); err != nil {
		t.Fatal(err)
	}

	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	if err := zipped.Close(); err != nil {
		t.Fatal(err)
	}

	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(buffer.Bytes())
	}))
	t.Cleanup(server.Close)

	sum := sha256.Sum256(buffer.Bytes())

	return server.URL + "/acme.tar.gz#sha256=" + hex.EncodeToString(sum[:]), server.Client()
}

func TestRemotePluginCommands(t *testing.T) {
	home, directory := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("TAITO_HOME", "")

	for _, variable := range []string{"taito_extensions", "taito_global_extensions", "taito_plugins", "taito_global_plugins"} {
		t.Setenv(variable, "")
	}

	archive, client := servePlugin(
		t,
		"version: 2\nname: acme\nsteps:\n  - workflow: env apply\n    after: secrets.genrate\n    run: [./typo]\n",
	)
	missing := "git+https://git.example.invalid/org/missing.git#v1"
	config := "version: 1\nplugins:\n  - " + archive + "\n  - " + missing + "\n"

	if err := os.WriteFile(
		filepath.Join(directory, "taito.yaml"),
		[]byte(config),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer

	app := &App{
		Stdin:  strings.NewReader(""),
		Stdout: &stdout,
		Stderr: &stderr,
		Runner: &processtest.Runner{},
		Dir:    directory,
	}

	// Validate checks the sources and leaves plugins that are not fetched.
	if err := run(context.Background(), app, []string{"config", "validate"}); err != nil {
		t.Fatal(err)
	}

	for _, source := range []string{archive, missing} {
		if !strings.Contains(stderr.String(), "note: plugin "+source+" is not fetched") {
			t.Errorf("stderr lacks a note for %s:\n%s", source, stderr.String())
		}
	}

	// Once fetched, its steps are checked like those of local plugins.
	source, err := remote.Parse(archive)

	if err != nil {
		t.Fatal(err)
	}

	cache := remote.Cache{Dir: filepath.Join(home, ".taito", "plugins"), Client: client}
	entry, err := cache.Fetch(context.Background(), source, false)

	if err != nil {
		t.Fatal(err)
	}

	manifest, _ := entry.Manifest(source)
	app = &App{
		Stdin:  strings.NewReader(""),
		Stdout: &stdout,
		Stderr: &stderr,
		Runner: &processtest.Runner{},
		Dir:    directory,
	}

	stderr.Reset()

	if err := run(context.Background(), app, []string{"config", "validate"}); err != nil ||
		!strings.Contains(
			stderr.String(),
			manifest+`: steps[0]: "env apply" is not a command that runs`,
		) {
		t.Fatalf("validate = %v, %s; want the warning of %s", err, stderr.String(), manifest)
	}

	stdout.Reset()
	app = &App{
		Stdin:  strings.NewReader(""),
		Stdout: &stdout,
		Stderr: &stderr,
		Runner: &processtest.Runner{},
		Dir:    directory,
	}

	if err := run(context.Background(), app, []string{"doctor"}); err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{
		"Remote plugin  " + archive + ": sha256 " + source.Checksum + " verified, cached",
		"Remote plugin  " + missing + ": missing; commands fetch it when they need it, or run 'taito-go extension fetch'",
	} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("doctor lacks %q:\n%s", want, stdout.String())
		}
	}

	// Fetch finds the cached plugin without the network.
	if err := os.WriteFile(
		filepath.Join(directory, "taito.yaml"),
		[]byte("version: 1\nplugins: ["+archive+"]\n"),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	stdout.Reset()
	stderr.Reset()

	if err := run(context.Background(), app, []string{"extension", "fetch"}); err != nil {
		t.Fatal(err)
	}

	if stdout.String() != archive+": cached, sha256 verified\n" || stderr.Len() != 0 {
		t.Errorf("fetch printed %q, %q", stdout.String(), stderr.String())
	}

	// An update leaves a checksum pin alone: it cannot change.
	stdout.Reset()

	if err := run(
		context.Background(),
		app,
		[]string{"extension", "fetch", "--update"},
	); err != nil {
		t.Fatal(err)
	}

	want := archive + ": pinned to sha256 " + source.Checksum + ", up to date\n"

	if stdout.String() != want || stderr.Len() != 0 {
		t.Errorf("fetch --update printed %q, %q; want %q", stdout.String(), stderr.String(), want)
	}
}
