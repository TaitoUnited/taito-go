package ops

import (
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/compose"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
)

// ComposeVariables are the variables that the compose commands add to the
// environment of Docker Compose, which interpolates the Compose files with
// them on every command.
type ComposeVariables struct {
	// Shown are the variables that the command computes, such as
	// dockerfile of start --prod. Plans print them.
	Shown []string
	// Inherited are the variables section of the environment and the
	// TAITO_* values. Plans list their names and leave their values out.
	Inherited []string
}

// Production sets dockerfile to Dockerfile.build, as start --prod of the
// docker-compose plugin of Taito CLI (Bash) did, so that Compose files that
// read ${dockerfile} build the production images.
func (variables *ComposeVariables) Production() {
	variables.Shown = slices.DeleteFunc(slices.Clone(variables.Shown), func(entry string) bool {
		return strings.HasPrefix(entry, "dockerfile=")
	})
	variables.Shown = append(variables.Shown, "dockerfile=Dockerfile.build")
}

// ComposeEnvironment returns the variables that Docker Compose gets for
// config: the variables section of the environment and the TAITO_* values
// (ProjectEnvironment).
func ComposeEnvironment(config project.Effective) ComposeVariables {
	return ComposeVariables{Inherited: ProjectEnvironment(config, "")}
}

// ComposeProject returns the Compose project of config, on the Docker
// engine of compose.host when the environment sets one.
func ComposeProject(config project.Effective) (compose.Project, error) {
	if config.Compose == nil {
		return compose.Project{}, fmt.Errorf(
			"configure compose in %s to use the host Compose commands",
			config.Path,
		)
	}

	result := compose.Project{
		Directory: config.Directory,
		Name:      config.Compose.ProjectName,
		Files:     config.Compose.Files,
	}

	if config.Compose.Host != "" {
		host, err := compose.ParseHost(config.Compose.Host)

		if err != nil {
			return compose.Project{}, fmt.Errorf("compose.host %w", err)
		}

		result.Host = &host
	}

	additions, err := ComposeGenerated(config)

	if err != nil {
		return compose.Project{}, err
	}

	if additions != nil {
		result.Files = additions.Files
		result.Generated = []process.File{additions.File}
		result.SecretRefs = additions.SecretRefs
	}

	return result, nil
}

// ComposeRuns reports whether Docker Compose runs in the environment of
// config: in local, on the Docker engine of this computer, or in an
// environment whose compose section sets host, on that server. In any
// other environment the settings would recreate the local containers.
func ComposeRuns(config project.Effective) bool {
	return config.Environment == project.LocalEnvironment ||
		config.Compose != nil && config.Compose.Host != ""
}

// ComposeService returns the Compose service of a target name: the one
// that compose.targets maps it to, or the name itself.
func ComposeService(config project.Effective, name string) string {
	if config.Compose != nil {
		if service, found := config.Compose.Targets[name]; found {
			return service
		}
	}

	return name
}

// SecretInput is a secret whose value a command reads on stdin.
type SecretInput struct {
	// Name is the name of the secret under secrets.
	Name string
	// Path is where the command writes it, for plans.
	Path string
}

// ComposeSecrets returns the command that copies the secrets of
// compose.secrets to the server of compose.host, over one SSH connection,
// and the secrets that it reads on stdin, by its index, in the order that
// compose.SecretStream takes them. The values are read when the command
// runs; they never appear in it. It returns nothing for an environment
// without compose.secrets.
func ComposeSecrets(config project.Effective) ([]process.Command, map[int][]SecretInput, error) {
	if config.Compose == nil || config.Compose.Secrets == nil {
		return nil, nil, nil
	}

	target, err := ComposeProject(config)

	if err != nil {
		return nil, nil, err
	}

	if !target.Remote() {
		return nil, nil, errors.New("compose.secrets needs compose.host")
	}

	directory := config.Compose.Secrets.Directory
	names := config.Compose.Secrets.SecretNames(config.Secrets)
	access := compose.SecretAccess{Group: config.Compose.Secrets.Group}

	if err := access.Validate(); err != nil {
		return nil, nil, fmt.Errorf("compose.secrets.%w", err)
	}

	var inputs []SecretInput

	for _, name := range names {
		// Validation allows no other names; the file name on the server
		// must stay in directory.
		if !project.ValidName(name) {
			return nil, nil, fmt.Errorf("invalid secret name %q for compose.secrets", name)
		}

		if err := CheckSecret(config, name); err != nil {
			return nil, nil, err
		}

		inputs = append(inputs, SecretInput{Name: name, Path: path.Join(directory, name)})
	}

	return []process.Command{
		target.Host.CopySecrets(directory, names, access),
	}, map[int][]SecretInput{
		0: inputs,
	}, nil
}

// ComposePreflight is what Taito checks and prepares before the commands
// of a compose command or step run.
type ComposePreflight struct {
	// Check interpolates the Compose files with the variables of the
	// commands, for the actions that create containers: Compose warns
	// about each variable that is not set (compose.UnsetVariables). It is
	// nil for the other actions.
	Check *process.Command
	// Host is the server of compose.host, or nil for the Docker engine of
	// this computer.
	Host *compose.Host
	// Registry is compose.registry, for the actions that may pull images
	// on the server, or nil.
	Registry *project.ComposeRegistry
}

// NewComposePreflight returns the preflight of request, a request of the
// compose commands or steps of config.
func NewComposePreflight(config project.Effective, request compose.Request) ComposePreflight {
	var preflight ComposePreflight

	if check, ok := request.Check(); ok {
		preflight.Check = &check

		if request.Project.Remote() && config.Compose != nil {
			preflight.Registry = config.Compose.Registry
		}
	}

	preflight.Host = request.Project.Host

	return preflight
}

// ComposeStep plans a compose step of a workflow: "up" copies the secrets
// of compose.secrets, pulls the images and starts the containers in the
// background, "down" removes the containers, and "status" lists them.
// services limits up to those services, by target or service name.
func ComposeStep(
	config project.Effective,
	action string,
	services []string,
	imageTag string,
	variables ComposeVariables,
) ([]process.Command, map[int][]SecretInput, ComposePreflight, error) {
	if !ComposeRuns(config) {
		return nil, nil, ComposePreflight{}, fmt.Errorf(
			"compose steps run in local, or in an environment with compose.host; set environments.%s.compose.host to run Docker Compose on a server",
			config.Environment,
		)
	}

	target, err := ComposeProject(config)

	if err != nil {
		return nil, nil, ComposePreflight{}, err
	}

	request := compose.Request{
		Project:   target,
		Action:    action,
		Variables: slices.Clone(variables.Shown),
		Inherited: variables.Inherited,
	}

	var (
		commands []process.Command
		inputs   map[int][]SecretInput
	)

	switch action {
	case "up":
		request.Action = "deploy"

		for _, service := range services {
			request.Services = append(request.Services, ComposeService(config, service))
		}

		if imageTag != "" {
			request.Variables = append(request.Variables, project.TaitoImageTag+"="+imageTag)
			request.Variables = append(request.Variables, imageReferences(config, imageTag)...)
		}

		if imageTag != "" && config.Compose.ImageTagVariable != "" {
			request.Variables = append(
				request.Variables,
				config.Compose.ImageTagVariable+"="+imageTag,
			)
		}

		if commands, inputs, err = ComposeSecrets(config); err != nil {
			return nil, nil, ComposePreflight{}, err
		}
	case "down", "status":
	default:
		return nil, nil, ComposePreflight{}, fmt.Errorf("unknown Compose step %q", action)
	}

	planned, err := request.Plan(false)

	if err != nil {
		return nil, nil, ComposePreflight{}, err
	}

	if action == "up" {
		// The stack that the git worktrees share starts first.
		prepare, err := SharedPrepare(config)

		if err != nil {
			return nil, nil, ComposePreflight{}, err
		}

		if len(prepare) > 0 {
			shifted := make(map[int][]SecretInput, len(inputs))

			for index, input := range inputs {
				shifted[index+len(prepare)] = input
			}

			commands, inputs = append(prepare, commands...), shifted
		}
	}

	return append(commands, planned...), inputs, NewComposePreflight(config, request), nil
}
