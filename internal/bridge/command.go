package bridge

import (
	"cmp"
	"os"
)

// commandVariable names the command that runs Taito CLI on the host. The
// Go launcher sets it for itself and for the container of the
// compatibility runtime, so that messages suggest, and host scripts run,
// the command that the user typed. A Taito CLI 1.x launcher does not set
// it, and the command is then taito.
const commandVariable = "taito_go_command"

// commandName is the command that runs Taito CLI on the host.
func commandName() string {
	return cmp.Or(os.Getenv(commandVariable), "taito")
}
