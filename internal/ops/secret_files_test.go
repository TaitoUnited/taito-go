package ops

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestSecretFiles(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())

	files := &SecretFiles{}
	reads := 0
	read := func() ([]byte, error) {
		reads++
		return []byte("value"), nil
	}

	path, err := files.WriteOnce("a.pem", read)

	if err != nil {
		t.Fatal(err)
	}

	// A second write of the same file reads nothing.
	if again, err := files.WriteOnce("a.pem", read); err != nil || again != path || reads != 1 {
		t.Errorf("second WriteOnce: %q, %v, %d reads", again, err, reads)
	}

	file, _ := os.Stat(path)
	directory, _ := os.Stat(filepath.Dir(path))

	if file == nil || file.Mode().Perm() != 0o600 || directory == nil ||
		directory.Mode().Perm() != 0o700 {
		t.Errorf("modes: file %v, directory %v", file, directory)
	}

	// A failed read writes nothing.
	if _, err := files.WriteOnce("b.pem", func() ([]byte, error) {
		return nil, errors.New("no value")
	}); err == nil {
		t.Error("WriteOnce wrote a value that it could not read")
	}

	if err := files.Remove(); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(filepath.Dir(path)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("directory left: %v", err)
	}

	if _, err := files.Write("c.pem", nil); err == nil {
		t.Error("wrote after Remove")
	}

	var none *SecretFiles

	if _, err := none.Write("d.pem", nil); err == nil || none.Remove() != nil {
		t.Error("a nil SecretFiles wrote or failed to remove")
	}
}
