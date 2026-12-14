package bridge

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSecretExportIsPrivateAndAtomic(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test-secret")

	if err := runSecretFile(
		strings.NewReader("aGVsbG8K"),
		[]string{dir, "test-secret", "file"},
	); err != nil {
		t.Fatal(err)
	}

	if err := runSecretFile(
		strings.NewReader("aGVsbG8K!!"),
		[]string{dir, "test-secret", "file"},
	); err == nil {
		t.Fatal("expected invalid base64 to fail")
	}

	data, err := os.ReadFile(path)

	if err != nil {
		t.Fatal(err)
	}

	if string(data) != "hello\n" {
		t.Fatalf("previous file was changed: %q", data)
	}

	info, err := os.Stat(path)

	if err != nil {
		t.Fatal(err)
	}

	if info.Mode().Perm() != 0600 {
		t.Fatalf("secret mode = %o, want 0600", info.Mode().Perm())
	}

	if err := runSecretFile(
		strings.NewReader("other"),
		[]string{dir, "../outside", "literal"},
	); err == nil {
		t.Fatal("expected path traversal to fail")
	}
}
