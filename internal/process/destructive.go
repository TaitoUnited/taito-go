package process

import (
	"path/filepath"
	"slices"
	"strings"
)

// Destructive reports whether command removes what cannot be had back by
// running it again, such as a database, the resources of a Terraform
// module, a Helm release, a secret or the volumes of a Compose project,
// so that a plan can point it out. It reads the arguments only: a
// statement that a client reads from a file or stdin is not seen.
func Destructive(command Command) bool {
	if len(command.Arguments) == 0 {
		return false
	}

	args := command.Arguments[1:]
	has := func(words ...string) bool {
		return slices.ContainsFunc(
			args,
			func(arg string) bool { return slices.Contains(words, arg) },
		)
	}

	switch filepath.Base(command.Arguments[0]) {
	case "terraform", "tofu":
		return has("destroy") || has("apply") && has("-destroy")
	case "pulumi":
		return has("destroy") || has("stack") && has("rm", "remove")
	case "helm":
		return has("uninstall", "delete")
	case "kubectl", "gcloud", "az", "upctl":
		return has("delete")
	case "aws":
		return slices.ContainsFunc(
			args,
			func(arg string) bool { return strings.HasPrefix(arg, "delete-") },
		)
	case "docker":
		return has("compose") && has("down") && has("--volumes", "-v", "--rmi")
	case "psql", "mysql":
		return slices.ContainsFunc(
			args,
			func(arg string) bool { return strings.Contains(strings.ToUpper(arg), "DROP ") },
		)
	case "sqitch":
		return has("revert")
	case "rm":
		return true
	}

	return false
}
