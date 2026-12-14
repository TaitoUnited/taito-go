package git

import (
	"context"
	"errors"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/process"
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
	return process.Tool{
		Name:      "git",
		Directory: repo.Directory,
		Runner:    repo.Runner,
		Streams:   repo.Streams,
	}
}

// output runs a Git query and returns its trimmed stdout. Diagnostics are
// captured into the error.
func (repo Repository) output(ctx context.Context, args ...string) (string, error) {
	output, err := repo.git().Output(ctx, args...)
	return strings.TrimSpace(string(output)), err
}

// Ignored reports whether Git ignores path, so that it is never committed.
// known is false outside a Git repository, or when Git cannot tell, such
// as when it is not installed.
func (repo Repository) Ignored(ctx context.Context, path string) (ignored, known bool) {
	_, err := repo.output(ctx, "check-ignore", "--quiet", "--", path)

	var exit interface{ ExitCode() int }

	switch {
	case err == nil:
		return true, true
	case errors.As(err, &exit) && exit.ExitCode() == 1:
		return false, true
	default:
		return false, false
	}
}

// InWorkTree reports whether the directory of the repository is inside a
// Git working tree. It is false when Git is not installed.
func (repo Repository) InWorkTree(ctx context.Context) bool {
	inside, err := repo.output(ctx, "rev-parse", "--is-inside-work-tree")

	return err == nil && inside == "true"
}
