package ops

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"

	"github.com/TaitoUnited/taito-go/internal/secret"
)

// SecretFilesPlaceholder stands for the directory of secret files in a
// plan, which reads no secret and writes no file.
const SecretFilesPlaceholder = "TEMPORARY_DIRECTORY"

// SecretFiles is a temporary directory for the secrets that a command
// gives a tool as files, such as the TLS certificates of a database or the
// secretFiles of a task. The directory has mode 0700 and each file mode
// 0600. It is created at the first Write, and Remove removes it with its
// files. The zero value is ready to use, and a nil SecretFiles writes
// nothing: Write fails.
type SecretFiles struct {
	mu        sync.Mutex
	directory string
	removed   bool
	// written are the files that WriteOnce wrote, by name.
	written map[string]bool
}

// Directory returns the directory, which it creates the first time. Its
// path is the real one, without symbolic links: Docker Desktop shares the
// real path, such as /private/var on macOS.
func (files *SecretFiles) Directory() (string, error) {
	if files == nil {
		return "", errors.New("no directory for secret files: this command writes none")
	}

	files.mu.Lock()
	defer files.mu.Unlock()

	if files.removed {
		return "", errors.New("the directory of the secret files is removed already")
	}

	if files.directory != "" {
		return files.directory, nil
	}

	// MkdirTemp gives the directory mode 0700.
	directory, err := os.MkdirTemp("", "taito-secrets-")

	if err != nil {
		return "", fmt.Errorf("create a directory for secret files: %w", err)
	}

	if resolved, err := filepath.EvalSymlinks(directory); err == nil {
		directory = resolved
	}

	files.directory = directory

	return directory, nil
}

// Write writes value to the file name in the directory, with mode 0600,
// and returns its path.
func (files *SecretFiles) Write(name string, value []byte) (string, error) {
	directory, err := files.Directory()

	if err != nil {
		return "", err
	}

	if err := secret.WriteFile(directory, name, func(file io.Writer) error {
		_, err := file.Write(value)
		return err
	}); err != nil {
		return "", err
	}

	return filepath.Join(directory, name), nil
}

// WriteOnce writes the value that read returns to the file name, as Write
// does, unless an earlier WriteOnce wrote that file: then it returns its
// path without calling read. A command that connects to one database more
// than once reads its secrets once.
func (files *SecretFiles) WriteOnce(name string, read func() ([]byte, error)) (string, error) {
	directory, err := files.Directory()

	if err != nil {
		return "", err
	}

	files.mu.Lock()
	written := files.written[name]
	files.mu.Unlock()

	if written {
		return filepath.Join(directory, name), nil
	}

	value, err := read()

	if err != nil {
		return "", err
	}

	path, err := files.Write(name, value)

	if err != nil {
		return "", err
	}

	files.mu.Lock()

	if files.written == nil {
		files.written = map[string]bool{}
	}

	files.written[name] = true
	files.mu.Unlock()

	return path, nil
}

// Remove removes the directory and its files, if Directory created it.
// Later writes fail.
func (files *SecretFiles) Remove() error {
	if files == nil {
		return nil
	}

	files.mu.Lock()
	defer files.mu.Unlock()

	files.removed = true

	if files.directory == "" {
		return nil
	}

	directory := files.directory
	files.directory = ""

	if err := os.RemoveAll(directory); err != nil {
		return fmt.Errorf("remove the secret files in %s: %w", directory, err)
	}

	return nil
}
