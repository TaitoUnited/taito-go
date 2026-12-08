// Package fsutil holds file system helpers.
package fsutil

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// WriteAtomic writes path through write, so that readers see either the
// old file or the complete new one: the data goes to a temporary file in
// the same directory, which is synced and then renamed over path. Missing
// directories are created, searchable where perm is readable.
func WriteAtomic(path string, perm fs.FileMode, write func(io.Writer) error) error {
	directory := filepath.Dir(path)

	if err := os.MkdirAll(directory, perm|(perm&0o444)>>2); err != nil {
		return fmt.Errorf("prepare %s: %w", directory, err)
	}

	file, err := os.CreateTemp(directory, "."+filepath.Base(path)+".tmp-")

	if err != nil {
		return fmt.Errorf("create %s: %w", path, err)
	}

	defer os.Remove(file.Name())

	err = errors.Join(write(file), file.Chmod(perm), file.Sync())

	if err := errors.Join(err, file.Close()); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}

	if err := os.Rename(file.Name(), path); err != nil {
		return fmt.Errorf("replace %s: %w", path, err)
	}

	return nil
}
