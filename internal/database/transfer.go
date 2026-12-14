package database

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/TaitoUnited/taito-go/internal/process"
)

func writeDatabaseDump(
	ctx context.Context,
	runner process.Runner,
	streams process.IO,
	file string,
	command process.Command,
	dialect string,
) error {
	// Stage output on the same filesystem so a failed backup cannot replace
	// an existing dump. The private directory also protects incomplete data.
	directory, err := os.MkdirTemp(filepath.Dir(file), ".taito-dump-")

	if err != nil {
		return fmt.Errorf("prepare database dump: %w", err)
	}

	defer os.RemoveAll(directory)

	staged := filepath.Join(directory, "dump")

	if dialect == "postgres" {
		streams.Stdout = nil

		if err := runner.Run(ctx, command.With("-f", staged), streams); err != nil {
			return err
		}
	} else {
		output, err := os.OpenFile(staged, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)

		if err != nil {
			return fmt.Errorf("open database dump: %w", err)
		}

		streams.Stdout = output
		runErr := runner.Run(ctx, command, streams)
		closeErr := output.Close()

		if runErr != nil {
			return runErr
		}

		if closeErr != nil {
			return fmt.Errorf("close database dump: %w", closeErr)
		}
	}

	info, err := os.Stat(staged)

	if err != nil {
		return fmt.Errorf("inspect database dump: %w", err)
	}

	mode := os.FileMode(0600)

	if info.IsDir() {
		mode = 0700
	}

	if err := os.Chmod(staged, mode); err != nil {
		return fmt.Errorf("set database dump permissions: %w", err)
	}

	if err := os.Rename(staged, file); err != nil {
		return fmt.Errorf("publish database dump: %w", err)
	}

	return nil
}
