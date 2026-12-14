package bridge

import (
	"slices"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/cliname"
)

func TestCommandNameIsTaitoUnderA1xLauncher(t *testing.T) {
	t.Setenv(commandVariable, "")

	if got := commandName(); got != "taito" {
		t.Errorf("commandName() = %q without %s, want taito", got, commandVariable)
	}

	got := retiredCommand("util-browser")

	if got != "util browser was retired. Configure a link and run 'taito open NAME'." {
		t.Errorf("retired command under a 1.x launcher: %q", got)
	}

	t.Setenv(commandVariable, cliname.Command)

	if got := retiredCommand(
		"util-browser",
	); got != "util browser was retired. Configure a link and run '"+cliname.Command+" open NAME'." {
		t.Errorf("retired command under the Go launcher: %q", got)
	}
}

// TestContainerGetsTheCommandName checks that the container of the
// compatibility runtime gets the command that the Go launcher runs as.
func TestContainerGetsTheCommandName(t *testing.T) {
	t.Setenv(commandVariable, cliname.Command)

	settings := (&host{}).dockerSettings(&hostQueues{})

	if !slices.Contains(settings, commandVariable+"="+cliname.Command) {
		t.Errorf("docker settings lack %s=%s: %q", commandVariable, cliname.Command, settings)
	}
}
