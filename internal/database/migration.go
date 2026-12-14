package database

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/TaitoUnited/taito-go/internal/process"
)

type Migration struct {
	Directory  string
	Dialect    string
	Connection Connection
	Runner     process.Runner
	Streams    process.IO
}

// Run runs a Sqitch operation with options.
func (migration Migration) Run(ctx context.Context, operation string, options []string) error {
	step, err := migration.Command(operation, options)

	if err != nil {
		return err
	}

	return process.Use(migration.Runner).Run(ctx, step, migration.Streams)
}

// Command returns the sqitch command of an operation with options.
func (migration Migration) Command(operation string, options []string) (process.Command, error) {
	switch operation {
	case "add", "deploy", "revert", "rebase", "log", "status", "verify":
	default:
		return process.Command{}, fmt.Errorf("unknown Sqitch operation %q", operation)
	}

	if _, err := os.Stat(filepath.Join(migration.Directory, "sqitch.conf")); err != nil {
		return process.Command{}, fmt.Errorf("inspect Sqitch configuration: %w", err)
	}

	db := migration.Connection

	var arguments []string

	if operation != "add" {
		arguments = append(arguments, "-h", db.Host, "-p", db.Port, "-d", db.Name, "-u", db.User)

		if migration.Dialect == "mysql" {
			arguments = append(arguments, "--registry", db.Name)

			for _, option := range db.MySQLTLS.options() {
				arguments = append(arguments, "--set", option[2:])
			}
		}
	}

	arguments = append(arguments, operation)
	arguments = append(arguments, options...)

	step := process.New(migration.Directory, "sqitch").With(arguments...)
	step.Environment = db.Environment
	step.Secrets = passwordSecret("SQITCH_PASSWORD", db.Password)

	return step, nil
}
