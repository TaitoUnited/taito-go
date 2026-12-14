package bridge

import (
	"os"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/cliname"
)

// TestMain runs the tests as the Go launcher runs the runtime: with the
// command name that host.main sets, which tests of host.main set anyway.
func TestMain(m *testing.M) {
	_ = os.Setenv(commandVariable, cliname.Command)

	os.Exit(m.Run())
}
