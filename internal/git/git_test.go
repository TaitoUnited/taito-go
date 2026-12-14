package git

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

var ctx = context.Background()

func TestCheckoutCreatesBranchAfterConfirmation(t *testing.T) {
	runner := &processtest.Runner{}
	runner.On("git", "check-ref-format", "--branch", "feat/x").Returns("feat/x\n")
	runner.On("git", "check-ref-format", "--branch", "dev").Returns("dev\n")
	runner.On("git", "show-ref").Fails(1, "")

	var out bytes.Buffer

	repo := Repository{
		Runner:  runner,
		Streams: process.IO{Stdin: strings.NewReader("\nn\n"), Stdout: &out},
	}

	if err := repo.Checkout(ctx, Branch{Source: "dev", Destination: "feat/x"}); err != nil {
		t.Fatal(err)
	}

	want := []string{
		"git check-ref-format --branch feat/x",
		"git check-ref-format --branch dev",
		"git show-ref --verify --quiet refs/heads/feat/x",
		"git show-ref --verify --quiet refs/remotes/origin/feat/x",
		"git switch -- dev",
		"git pull",
		"git switch -c feat/x",
	}

	if got := runner.Text(); got != strings.Join(want, "\n") {
		t.Fatalf("commands:\n%s", got)
	}

	if !strings.Contains(out.String(), "Push feat/x to origin? [y/N]") {
		t.Fatalf("output = %q", out.String())
	}
}

func TestCheckoutCancelled(t *testing.T) {
	runner := &processtest.Runner{}
	runner.On("git", "check-ref-format", "--branch", "feat/x").Returns("feat/x")
	runner.On("git", "check-ref-format", "--branch", "dev").Returns("dev")
	runner.On("git", "show-ref").Fails(1, "")
	repo := Repository{
		Runner:  runner,
		Streams: process.IO{Stdin: strings.NewReader("n\n"), Stdout: &bytes.Buffer{}},
	}
	err := repo.Checkout(ctx, Branch{Source: "dev", Destination: "feat/x"})

	if !errors.As(err, new(aborted)) {
		t.Fatalf("error = %v", err)
	}
}

func TestCheckoutStopsWhenTheBranchLookupFails(t *testing.T) {
	runner := &processtest.Runner{}
	runner.On("git", "check-ref-format", "--branch", "feat/x").Returns("feat/x")
	runner.On("git", "check-ref-format", "--branch", "dev").Returns("dev")
	runner.On("git", "show-ref").Fails(128, "fatal: not a git repository")

	var out bytes.Buffer

	repo := Repository{
		Runner:  runner,
		Streams: process.IO{Stdin: strings.NewReader("y\n"), Stdout: &out},
	}

	if err := repo.Checkout(
		ctx,
		Branch{Source: "dev", Destination: "feat/x"},
	); err == nil ||
		out.Len() != 0 {
		t.Fatalf("error = %v, asked %q", err, out.String())
	}
}

func TestCheckoutRejectsInvalidBranch(t *testing.T) {
	runner := &processtest.Runner{}
	runner.On("git", "check-ref-format").Fails(1, "")
	err := Repository{Runner: runner}.Checkout(ctx, Branch{Source: "dev", Destination: "bad..name"})

	if err == nil || !strings.Contains(err.Error(), "invalid Git branch name") {
		t.Fatalf("error = %v", err)
	}
}
