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
	_ = os.Unsetenv("TAITO_TOOLS")
	_ = os.Unsetenv("TAITO_TOOLS_IMAGE")

	// The tests run no program, so they need none on PATH.
	lookPath = func(name string) (string, error) { return "/usr/bin/" + name, nil }

	code := m.Run()

	_ = os.RemoveAll(home)

	os.Exit(code)
}
