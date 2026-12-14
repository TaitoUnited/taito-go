package terraform

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"

	"github.com/TaitoUnited/taito-go/internal/process"
)

// Deployment runs Terraform in Directory. State is optional and selects a
// local state file: with LocalBackend, the path of the local backend that
// the module declares, given to terraform init; without, the deprecated
// -state option of each command, which works without a backend block.
type Deployment struct {
	Directory    string
	State        string
	LocalBackend bool
	Backend      []string
	InitOptions  []string
	PlanOptions  []string
	ApplyOptions []string
	ImportState  bool
}

func (deployment Deployment) Commands(
	operation string,
	options []string,
) ([]process.Command, error) {
	commands, err := deployment.Initialize(true, operation != "plan" && deployment.ImportState)

	if err != nil {
		return nil, err
	}

	if operation == "plan" {
		// Terraform reads these variables before explicit CLI options. Clear
		// them for init so a dry run cannot migrate or copy backend state.
		commands[0].Environment = []string{"TF_CLI_ARGS=", "TF_CLI_ARGS_init="}
	}

	if operation == "" {
		return commands, nil
	}

	operationOptions := deployment.ApplyOptions

	if operation == "plan" {
		operationOptions = deployment.PlanOptions
	}

	args := slices.Clone(operationOptions)

	if deployment.State != "" && !deployment.LocalBackend {
		// -state applies to the local backend only; remote backends ignore it.
		args = append(args, "-state="+deployment.State)
	}

	args = append(args, options...)
	action, err := deployment.Action(operation, args)

	if err != nil {
		return nil, err
	}

	return append(commands, action), nil
}

func (deployment Deployment) Initialize(reconfigure, importState bool) ([]process.Command, error) {
	init := []string{"init"}

	if reconfigure {
		init = append(init, "-reconfigure")
	}

	backend := deployment.Backend

	if deployment.State != "" && deployment.LocalBackend {
		backend = append(slices.Clone(backend), "-backend-config=path="+deployment.State)
	}

	commands := []process.Command{
		deployment.command(slices.Concat(init, deployment.InitOptions, backend)...),
	}

	if importState {
		info, err := os.Stat(filepath.Join(deployment.Directory, "import_state"))

		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("inspect Terraform state importer: %w", err)
		}

		if err == nil && info.Mode().IsRegular() {
			commands = append(commands, process.New(deployment.Directory, "./import_state"))
		}
	}

	return commands, nil
}

func (deployment Deployment) Action(operation string, options []string) (process.Command, error) {
	switch operation {
	case "plan", "apply", "destroy", "output":
		return deployment.command(append([]string{operation}, options...)...), nil
	default:
		return process.Command{}, fmt.Errorf("unknown Terraform deployment operation %q", operation)
	}
}

func (deployment Deployment) command(args ...string) process.Command {
	return process.New(deployment.Directory, "terraform").With(args...)
}

// localBackend matches a backend "local" block at the start of a line, as
// terraform fmt writes it.
var localBackend = regexp.MustCompile(`(?m)^[ \t]*backend[ \t]+"local"[ \t]*\{`)

// DeclaresLocalBackend reports whether a .tf file of the module in
// directory declares the local backend. It reads the files as text,
// without parsing HCL: a commented block with # or // at the start of the
// line does not count, a block comment does.
func DeclaresLocalBackend(directory string) bool {
	files, err := filepath.Glob(filepath.Join(directory, "*.tf"))

	if err != nil {
		return false
	}

	for _, file := range files {
		if data, err := os.ReadFile(file); err == nil && localBackend.Match(data) {
			return true
		}
	}

	return false
}
