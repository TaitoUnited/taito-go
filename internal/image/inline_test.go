package image

import (
	"context"
	"errors"
	"io"
	"strings"
	"syscall"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

func inlineBuild(runner process.Runner) InlineBuild {
	return InlineBuild{
		Context:      ".",
		Dockerfile:   "Dockerfile",
		BuilderCache: "registry/app-builder:dev",
		PullCache:    true,
		BuilderTags:  []string{"app-builder"},
		RuntimeTags:  []string{"app"},
		Runner:       runner,
	}
}

func TestInlineBuildToleratesAMissingCacheImage(t *testing.T) {
	runner := &processtest.Runner{}
	runner.On("docker", "pull").Fails(1, "manifest unknown")

	if err := inlineBuild(runner).Run(context.Background()); err != nil {
		t.Fatal(err)
	}

	if lines := runner.Lines(); len(lines) != 3 ||
		!strings.HasPrefix(lines[2], "docker buildx build --load") {
		t.Fatalf("ran %q", lines)
	}
}

func TestInlineBuildStopsWhenThePullIsInterrupted(t *testing.T) {
	runner := &interruptingRunner{}
	err := inlineBuild(runner).Run(context.Background())

	var interrupted process.Interrupted

	if !errors.As(err, &interrupted) || runner.calls != 1 {
		t.Fatalf("error %v after %d commands", err, runner.calls)
	}
}

// interruptingRunner fails every command as if Ctrl-C was pressed.
type interruptingRunner struct{ calls int }

func (runner *interruptingRunner) Run(context.Context, process.Command, process.IO) error {
	runner.calls++
	return process.Interrupted{Signal: syscall.SIGINT}
}

func (runner *interruptingRunner) Output(
	context.Context,
	process.Command,
	io.Writer,
) ([]byte, error) {
	runner.calls++
	return nil, process.Interrupted{Signal: syscall.SIGINT}
}
