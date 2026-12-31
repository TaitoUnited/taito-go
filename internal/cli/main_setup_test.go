package cli

import (
	"os"
	"testing"
)

// TestMain keeps the user settings of the developer out of the tests.
func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "taito-home-")

	if err != nil {
		panic(err)
	}

	_ = os.Setenv("TAITO_HOME", home)
	_ = os.Unsetenv(timingsVariable)
	_ = os.Unsetenv("TAITO_TOOLS")
	_ = os.Unsetenv("TAITO_TOOLS_IMAGE")

	// A checkout of this repository in a linked git worktree must not turn
	// the projects of the tests into stacks of that worktree. The tests of
	// worktrees unset it.
	_ = os.Setenv(instanceVariable, "0")
	_ = os.Unsetenv(worktreeVariable)

	// The tests may run in the shell of an AI agent, and are not one. The
	// tests of the policy for agents set the environment themselves.
	_ = os.Setenv(agentVariable, "0")

	// The recording runner answers calls in their order, so the secrets
	// are looked up one by one.
	secretCheckWorkers = 1

	// The symbols of styled output depend on the locale.
	_ = os.Setenv("LC_ALL", "C.UTF-8")

	// The tests run no program, so they need none on PATH.
	lookPath = func(name string) (string, error) { return "/usr/bin/" + name, nil }

	// A task takes the place of taito, which here is the test binary: the
	// rest of the tests would not run, and Go would still report ok. The
	// tests that look at the process replace this again. The directory
	// of a test is removed after it, so nothing moves into it either.
	execProcess = func(string, []string, []string) error { return nil }
	changeDirectory = func(string) error { return nil }

	// The port of every database is open, as with its proxy running, so no
	// test starts a proxy by accident.
	listening = func(string) bool { return true }

	code := m.Run()

	_ = os.RemoveAll(home)

	os.Exit(code)
}
