package git

import (
	"context"
	"errors"
	"fmt"

	"github.com/TaitoUnited/taito-cli/internal/process"
	"github.com/TaitoUnited/taito-cli/internal/prompt"
)

type Branch struct {
	Directory   string `json:"directory,omitempty"`
	Source      string `json:"source"`
	Destination string `json:"destination"`
	Environment bool   `json:"environment,omitempty"`
}

// aborted reports a declined branch creation, with the exit status of a
// cancelled command.
type aborted struct{}

func (aborted) Error() string { return "cancelled" }
func (aborted) ExitCode() int { return 130 }

// Checkout switches to the destination branch, creating it from the source
// branch after confirmation when it does not exist yet. It runs in
// branch.Directory and asks on the streams of repo.
func (repo Repository) Checkout(ctx context.Context, branch Branch) error {
	repo.Directory = branch.Directory
	git, in, out := repo.git(), repo.Streams.Stdin, repo.Streams.Stdout

	if err := repo.validateBranch(ctx, branch.Destination); err != nil {
		return err
	}

	if err := repo.validateBranch(ctx, branch.Source); err != nil {
		return err
	}

	run := func(args ...string) error { return git.Run(ctx, args...) }

	local, err := repo.exists(ctx, "refs/heads/"+branch.Destination)

	if err != nil {
		return err
	}

	remote, err := repo.exists(ctx, "refs/remotes/origin/"+branch.Destination)

	if err != nil {
		return err
	}

	switch {
	case local:
		if err := run("switch", "--", branch.Destination); err != nil {
			return err
		}

		if branch.Environment {
			return run("branch", "--set-upstream-to=origin/"+branch.Destination, branch.Destination)
		}

		return nil
	case remote:
		return run("switch", "--track", "-c", branch.Destination, "origin/"+branch.Destination)
	}

	question := fmt.Sprintf("Create branch %s from %s? [Y/n] ", branch.Destination, branch.Source)
	confirmed, err := prompt.Confirm(ctx, in, out, question, true)

	if err != nil {
		return err
	}

	if !confirmed {
		_, _ = fmt.Fprintln(out, "Cancelled")
		return aborted{}
	}

	for _, args := range [][]string{
		{"switch", "--", branch.Source},
		{"pull"},
		{"switch", "-c", branch.Destination},
	} {
		if err := run(args...); err != nil {
			return err
		}
	}

	if branch.Environment {
		return run("push", "--no-verify", "-u", "origin", branch.Destination)
	}

	question = fmt.Sprintf("Push %s to origin? [y/N] ", branch.Destination)
	confirmed, err = prompt.Confirm(ctx, in, out, question, false)

	if err != nil || !confirmed {
		return err
	}

	if err := run("push", "--no-verify", "-u", "origin", branch.Destination); err != nil {
		fmt.Fprintf(out, "Push failed. Retry with git push -u origin %s.\n", branch.Destination)
		return err
	}

	return nil
}

func (repo Repository) validateBranch(ctx context.Context, name string) error {
	ref, err := repo.output(ctx, "check-ref-format", "--branch", name)

	if process.IsInterrupted(ctx, err) {
		return err
	}

	if err != nil || ref != name {
		return fmt.Errorf("invalid Git branch name %q", name)
	}

	return nil
}

// exists reports whether ref exists. show-ref exits with status 1 for a
// missing ref; other failures, such as an interruption or a broken
// repository, are errors.
func (repo Repository) exists(ctx context.Context, ref string) (bool, error) {
	_, err := repo.output(ctx, "show-ref", "--verify", "--quiet", ref)

	var exit interface{ ExitCode() int }

	switch {
	case err == nil:
		return true, nil
	case !process.IsInterrupted(ctx, err) && errors.As(err, &exit) && exit.ExitCode() == 1:
		return false, nil
	default:
		return false, fmt.Errorf("look up Git ref %s: %w", ref, err)
	}
}
