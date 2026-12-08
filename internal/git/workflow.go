package git

import (
	"context"
	"strings"

	"github.com/TaitoUnited/taito-cli/internal/process"
)

// Repository runs Git commands in Directory (the current directory when
// empty).
type Repository struct {
	Directory string
	Runner    process.Runner
	// Streams connect the commands that change the repository, and the
	// questions of Checkout.
	Streams process.IO
}

func (repo Repository) git() process.Tool {
	return process.Tool{Name: "git", Directory: repo.Directory, Runner: repo.Runner, Streams: repo.Streams}
}

// output runs a Git query and returns its trimmed stdout. Diagnostics are
// captured into the error.
func (repo Repository) output(ctx context.Context, args ...string) (string, error) {
	output, err := repo.git().Output(ctx, args...)
	return strings.TrimSpace(string(output)), err
}
