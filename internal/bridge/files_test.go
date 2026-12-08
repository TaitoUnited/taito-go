package bridge

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMoveFileCreatesTheDirectory(t *testing.T) {
	directory := t.TempDir()
	source := filepath.Join(directory, "key")

	if err := os.WriteFile(source, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}

	destination := filepath.Join(directory, "home", ".ssh", "key")

	if err := moveFile(source, destination, 0o600); err != nil {
		t.Fatal(err)
	}

	info, err := os.Stat(destination)

	if err != nil || info.Mode().Perm() != 0o600 || fileExists(source) {
		t.Fatalf("moved: %v, %v, source left: %v", info, err, fileExists(source))
	}
}

func TestCopyFileCopiesAcrossFileSystems(t *testing.T) {
	directory := t.TempDir()
	source, destination := filepath.Join(directory, "a"), filepath.Join(directory, "b")

	if err := os.WriteFile(source, []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := copyFile(source, destination, 0o600); err != nil {
		t.Fatal(err)
	}

	if data, err := os.ReadFile(destination); err != nil || string(data) != "data" {
		t.Fatalf("copied %q, %v", data, err)
	}
}

func TestTextHelpers(t *testing.T) {
	if before, after, found := cutLast("a/b/c", "/"); before != "a/b" || after != "c" || !found {
		t.Errorf("cutLast = %q, %q, %v", before, after, found)
	}

	if before, after, found := cutLast("abc", "/"); before != "abc" || after != "" || found {
		t.Errorf("cutLast without separator = %q, %q, %v", before, after, found)
	}

	if got := afterLast("a-b-c", "-"); got != "c" {
		t.Errorf("afterLast = %q", got)
	}

	if got := afterLast("abc", "--"); got != "abc" {
		t.Errorf("afterLast without separator = %q", got)
	}

	if got := singleQuote("it's"); got != `'it'\''s'` {
		t.Errorf("singleQuote = %s", got)
	}

	if got := singleQuote(""); got != "''" {
		t.Errorf("singleQuote empty = %s", got)
	}
}
