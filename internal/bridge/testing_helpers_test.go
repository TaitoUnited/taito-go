package bridge

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

// The shared helpers of the bridge tests.

// testStep is a step with env, args and a fake runner, writing its stdout
// and stderr to the returned buffer.
func testStep(
	t *testing.T,
	env map[string]string,
	args ...string,
) (nativeStep, *bytes.Buffer, *processtest.Runner) {
	t.Helper()

	var output bytes.Buffer

	runner := &processtest.Runner{}

	return nativeStep{
		ctx: t.Context(), runner: runner, streams: process.IO{Stdout: &output, Stderr: &output},
		getenv: func(name string) string { return env[name] }, args: args,
	}, &output, runner
}

// env looks up values like getenv.
func env(values map[string]string) func(string) string {
	return func(name string) string { return values[name] }
}

// runnerOf is the fake runner of a step made by testStep.
func runnerOf(step nativeStep) *processtest.Runner {
	return step.runner.(*processtest.Runner)
}

// exitCode is the exit status of err: 0 without an error and -1 for an
// error without a status.
func exitCode(err error) int {
	var status ExitStatus

	if errors.As(err, &status) {
		return int(status)
	}

	if err != nil {
		return -1
	}

	return 0
}

// writeFile writes content to path, creating its directory.
func writeFile(t *testing.T, path, content string, perm os.FileMode) {
	t.Helper()

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, []byte(content), perm); err != nil {
		t.Fatal(err)
	}
}
