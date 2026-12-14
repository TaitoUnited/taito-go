package ops

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/secret"
)

// SecretFile returns the file of the secret with the given alias when its
// store is a file, and ok false for the other stores. The path is absolute
// and inside the project root, also after its symbolic links.
func SecretFile(config project.Effective, alias string) (path string, ok bool, err error) {
	ref, found := config.Secrets[alias]

	if !found || ref.File == nil {
		return "", false, nil
	}

	path, err = secretFilePath(config, alias, ref.File)

	return path, err == nil, err
}

// secretFilePath resolves the file of a file store against the project
// root, and fails when it, or the part of it that exists, leads outside
// the root through a symbolic link.
func secretFilePath(
	config project.Effective,
	alias string,
	file *project.FileSecret,
) (string, error) {
	path := filepath.Join(config.Directory, filepath.FromSlash(file.Path))
	outside := fmt.Errorf(
		"secret %q: file %s is outside the project %s",
		alias,
		file.Path,
		config.Directory,
	)

	if !filepath.IsLocal(filepath.FromSlash(file.Path)) {
		return "", outside
	}

	root, err := filepath.EvalSymlinks(config.Directory)

	if err != nil {
		return "", fmt.Errorf("secret %q: %w", alias, err)
	}

	resolved, err := evalExisting(path)

	if err != nil {
		return "", fmt.Errorf("secret %q: %w", alias, err)
	}

	if relative, err := filepath.Rel(root, resolved); err != nil || !filepath.IsLocal(relative) {
		return "", outside
	}

	return path, nil
}

// evalExisting resolves the symbolic links of the longest part of path
// that exists, and keeps the rest as it is.
func evalExisting(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)

	switch {
	case err == nil:
		return resolved, nil
	case !errors.Is(err, fs.ErrNotExist):
		return "", err
	}

	parent := filepath.Dir(path)

	if parent == path {
		return path, nil
	}

	resolved, err = evalExisting(parent)

	return filepath.Join(resolved, filepath.Base(path)), err
}

// relativeSecretFile is the path of a secret file for messages: relative
// to the project root.
func relativeSecretFile(config project.Effective, path string) string {
	if relative, err := filepath.Rel(config.Directory, path); err == nil {
		return relative
	}

	return path
}

// readSecretFile reads the file of a file store; found is false when the
// file does not exist.
func (providers Providers) readSecretFile(
	config project.Effective,
	alias string,
	file *project.FileSecret,
) ([]byte, bool, error) {
	path, err := secretFilePath(config, alias, file)

	if err != nil {
		return nil, false, err
	}

	providers.trace("read secret %q from %s", alias, path)

	value, err := os.ReadFile(path)

	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, false, nil
	case err != nil:
		return nil, false, fmt.Errorf("read secret %q: %w", alias, err)
	}

	return value, true, nil
}

// writeSecretFile replaces the file of a file store, readable by the user
// only, in a directory that only the user may enter when Taito creates it.
// Without create the file must exist.
func (providers Providers) writeSecretFile(
	config project.Effective,
	alias string,
	file *project.FileSecret,
	value []byte,
	create bool,
) error {
	path, err := secretFilePath(config, alias, file)

	if err != nil {
		return err
	}

	if !create {
		if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf(
				"secret %q has no file at %s; pass --create to create it",
				alias,
				relativeSecretFile(config, path),
			)
		}
	}

	providers.trace("write secret %q to %s", alias, path)

	return secret.WriteFile(filepath.Dir(path), filepath.Base(path), func(out io.Writer) error {
		_, err := out.Write(value)
		return err
	})
}

// trace prints what a provider does without a command, such as reading a
// secret file, with --verbose. It never prints a value.
func (providers Providers) trace(format string, values ...any) {
	if providers.Trace != nil {
		_, _ = fmt.Fprintf(providers.Trace, "+ "+format+"\n", values...)
	}
}
