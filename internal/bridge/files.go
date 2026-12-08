package bridge

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// isFile reports whether path is a regular file, like [[ -f path ]].
func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// symlink reports whether path is a symbolic link, like [[ -L path ]].
func symlink(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode()&fs.ModeSymlink != 0
}

// directoryExists reports whether path is a directory, like [[ -d path ]].
func directoryExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// executableFile reports whether path is a regular file that someone can
// run.
func executableFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0
}

// moveFile moves a file like mv, creating the directory of destination.
// Across file systems, where renaming fails, it copies the file and
// removes the source. The destination gets the permissions perm.
func moveFile(source, destination string, perm fs.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(destination), 0o700); err != nil {
		return err
	}

	err := os.Rename(source, destination)

	if errors.Is(err, syscall.EXDEV) {
		err = copyFile(source, destination, perm)

		if err == nil {
			err = os.Remove(source)
		}
	}

	if err != nil {
		return err
	}

	return os.Chmod(destination, perm)
}

func copyFile(source, destination string, perm fs.FileMode) error {
	in, err := os.Open(source)

	if err != nil {
		return err
	}

	defer in.Close()

	out, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)

	if err != nil {
		return err
	}

	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}

	return out.Close()
}

// removeAll removes each of paths like os.RemoveAll.
func removeAll(paths ...string) error {
	for _, path := range paths {
		if err := os.RemoveAll(path); err != nil {
			return err
		}
	}

	return nil
}

// replaceInFile replaces every occurrence of old in an existing file.
func replaceInFile(path, old, replacement string) error {
	info, err := os.Stat(path)

	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	if err != nil {
		return err
	}

	data, err := os.ReadFile(path)

	if err != nil {
		return err
	}

	updated := strings.ReplaceAll(string(data), old, replacement)

	if updated == string(data) {
		return nil
	}

	return os.WriteFile(path, []byte(updated), info.Mode()&fs.ModePerm)
}
