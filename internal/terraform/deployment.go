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
//
// DataDir is the directory, relative to Directory, where Terraform keeps
// the backend that init selected, as TF_DATA_DIR. Environments that share
// a module directory each have their own, so that a run of one cannot
// change the backend of another between its init and its apply.
type Deployment struct {
	Directory    string
	DataDir      string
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
			importer := process.New(deployment.Directory, "./import_state")
			importer.Environment = deployment.environment()
			commands = append(commands, importer)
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

// command returns a Terraform call that takes its arguments from Taito
// only. Terraform adds the words of TF_CLI_ARGS and TF_CLI_ARGS_NAME to
// the command line, so that an inherited TF_CLI_ARGS_apply=-destroy would
// turn an apply into a destroy, and TF_CLI_ARGS_init=-migrate-state would
// copy state between backends: the program does not see them.
func (deployment Deployment) command(args ...string) process.Command {
	command := process.New(deployment.Directory, "terraform").With(args...)
	command.Environment = deployment.environment()
	command.Unset = []string{"TF_CLI_ARGS"}

	if len(args) > 0 {
		command.Unset = append(command.Unset, "TF_CLI_ARGS_"+args[0])
	}

	return command
}

func (deployment Deployment) environment() []string {
	if deployment.DataDir == "" {
		return nil
	}

	return []string{"TF_DATA_DIR=" + deployment.DataDir}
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
