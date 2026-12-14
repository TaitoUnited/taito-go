// Package admin manages encrypted administrator credential archives.
package admin

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"unicode/utf8"

	"github.com/TaitoUnited/taito-go/internal/fsutil"
	"github.com/TaitoUnited/taito-go/internal/process"
)

const archiveName = "admin_creds.enc"
const keyName = "taito_admin_key"

type Archive struct {
	Home   string
	Key    string
	Runner process.Runner
	Stderr io.Writer
}

func (archive Archive) Save(ctx context.Context) error {
	var paths []string

	for _, path := range []string{".aws", ".azure", ".config", ".kube"} {
		_, err := os.Lstat(filepath.Join(archive.Home, path))

		switch {
		case err == nil:
			paths = append(paths, path)
		case !errors.Is(err, os.ErrNotExist):
			return fmt.Errorf("inspect administrator credential directory %s: %w", path, err)
		}
	}

	if len(paths) == 0 {
		return errors.New("no administrator credential directories found")
	}

	pack := process.New(archive.Home, "tar", "-czf", "-", "--").With(paths...)
	encrypt := archive.openssl()

	return fsutil.WriteAtomic(
		filepath.Join(archive.directory(), archiveName),
		0o600,
		func(out io.Writer) error {
			return archive.encrypt(ctx, pack, encrypt, out)
		},
	)
}

func (archive Archive) encrypt(
	ctx context.Context,
	pack, encrypt process.Command,
	out io.Writer,
) error {
	input, output := io.Pipe()

	defer input.Close()

	runner := process.Use(archive.Runner)
	done := make(chan error, 1)

	go func() {
		err := runner.Run(ctx, pack, process.IO{Stdout: output, Stderr: archive.Stderr})
		_ = output.CloseWithError(err)

		done <- err
	}()

	encrypt.Stdin = input
	err := runner.Run(ctx, encrypt, process.IO{Stdout: out, Stderr: archive.Stderr})
	_ = input.Close()

	return errors.Join(err, <-done)
}

func (archive Archive) Restore(ctx context.Context) error {
	file, err := os.CreateTemp(archive.directory(), ".admin-restore-")

	if err != nil {
		return fmt.Errorf("prepare administrator archive restore: %w", err)
	}

	defer os.Remove(file.Name())
	defer file.Close()

	runner := process.Use(archive.Runner)
	decrypt := archive.openssl("-d", "-in", filepath.Join(archive.directory(), archiveName))

	if err := runner.Run(
		ctx,
		decrypt,
		process.IO{Stdout: file, Stderr: archive.Stderr},
	); err != nil {
		return fmt.Errorf("decrypt administrator credentials: %w", err)
	}

	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return err
	}

	extract := process.New(archive.Home, "tar", "-xzf", "-")
	extract.Stdin = file

	if err := runner.Run(ctx, extract, process.IO{Stderr: archive.Stderr}); err != nil {
		return fmt.Errorf("restore administrator credentials: %w", err)
	}

	return nil
}

func (archive Archive) directory() string { return filepath.Join(archive.Home, ".taito") }

func (archive Archive) openssl(options ...string) process.Command {
	command := process.New(
		"", "openssl", "aes-256-cbc", "-salt", "-pbkdf2", "-pass", "env:"+keyName,
	).With(options...)
	command.Secrets = []string{keyName + "=" + archive.Key}

	return command
}

// minKeyLength is the minimum length of an administrator key in characters.
const minKeyLength = 16

// errShortKey tells that an administrator key is shorter than minKeyLength.
//
//nolint:staticcheck // Printed as a sentence after "ERROR: ".
var errShortKey = fmt.Errorf("Encryption key must be at least %d characters long", minKeyLength)

// ValidateKey checks that key is long enough to encrypt the archive.
func ValidateKey(key string) error {
	if utf8.RuneCountInString(key) < minKeyLength {
		return errShortKey
	}

	return nil
}
