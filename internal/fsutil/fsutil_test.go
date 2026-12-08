package fsutil

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestWriteAtomic(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new", "file")

	if err := WriteAtomic(path, 0o640, func(out io.Writer) error {
		_, err := io.WriteString(out, "data")
		return err
	}); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(path)

	if err != nil || string(data) != "data" {
		t.Fatalf("read %q, %v", data, err)
	}

	if info, _ := os.Stat(path); info.Mode().Perm() != 0o640 {
		t.Fatalf("file mode %v", info.Mode())
	}

	if info, _ := os.Stat(filepath.Dir(path)); info.Mode().Perm() != 0o750 {
		t.Fatalf("directory mode %v", info.Mode())
	}
}

func TestWriteAtomicKeepsTheOldFileOnFailure(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "file")

	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}

	failure := errors.New("render failed")
	err := WriteAtomic(path, 0o600, func(out io.Writer) error {
		_, _ = io.WriteString(out, "partial")
		return failure
	})

	if !errors.Is(err, failure) {
		t.Fatalf("error = %v", err)
	}

	if data, _ := os.ReadFile(path); string(data) != "old" {
		t.Fatalf("file = %q", data)
	}

	if entries, _ := os.ReadDir(directory); len(entries) != 1 {
		t.Fatalf("left %d files", len(entries))
	}
}
