package ops

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"slices"
	"strconv"

	"github.com/TaitoUnited/taito-go/internal/compose"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
)

// ComposeVariables are the variables that the compose commands add to the
// environment of Docker Compose, which interpolates the Compose files with
// them on every command.
type ComposeVariables struct {
	// Shown are the variables that the command computes, such as
	// taito_env. Plans print them.
	Shown []string
	// Inherited are the settings of taito.yaml. Plans leave their values
	// out: legacy.variables may hold a local default password.
	Inherited []string
}

// LegacyComposeVariables returns the variables that Taito CLI 1.x gave Docker
// Compose, for a taito.yaml with a legacy section: the settings that the
// compatibility runtime exports for the environment (legacy.variables and the
// typed sections under their 1.x names), and taito_env, taito_target_env,
// the host user and dockerfile, which 1.x computed. Without a legacy section
// it returns none. environments are those that taito.yaml defines.
//
// The variables are those of the environment that the command resolved,
// local without --env, as in the compatibility runtime.
func LegacyComposeVariables(config project.Effective, environments []string) (ComposeVariables, error) {
	if config.Legacy == nil {
		return ComposeVariables{}, nil
	}

	settings, err := config.BashVariables(environments)

	if err != nil {
		return ComposeVariables{}, err
	}

	var variables ComposeVariables

	for _, name := range slices.Sorted(maps.Keys(settings)) {
		variables.Inherited = append(variables.Inherited, name+"="+settings[name])
	}

	// The docker-compose plugin of 1.x set dockerfile for start, and
	// Dockerfile.build with --prod, which the compose commands do not have.
	// Compose interpolates it on every command. legacy.variables cannot set
	// it: the name has no underscore.
	variables.Shown = []string{"taito_env=" + config.Environment, "taito_target_env=" + config.Environment, "dockerfile=Dockerfile"}

	// The 1.x launcher exported the host user, which Compose files pass to
	// builds as USER_UID. Windows has no user IDs.
	if uid, gid := os.Getuid(), os.Getgid(); uid >= 0 && gid >= 0 {
		variables.Shown = append(variables.Shown,
			"taito_host_user="+strconv.Itoa(uid)+":"+strconv.Itoa(gid),
			"taito_host_user_uid="+strconv.Itoa(uid),
			"taito_host_user_gid="+strconv.Itoa(gid),
		)
	}

	return variables, nil
}

// ComposeProject returns the Compose project of config, on the Docker
// engine of compose.host when the environment sets one.
func ComposeProject(config project.Effective) (compose.Project, error) {
	if config.Compose == nil {
		return compose.Project{}, fmt.Errorf("configure compose in %s to use the host Compose commands", config.Path)
	}

	result := compose.Project{Directory: config.Directory, Name: config.Compose.ProjectName, Files: config.Compose.Files}

	if config.Compose.Host != "" {
		host, err := compose.ParseHost(config.Compose.Host)

		if err != nil {
			return compose.Project{}, fmt.Errorf("compose.host %w", err)
		}

		result.Host = &host
	}

	return result, nil
}

// ComposeRuns reports whether Docker Compose runs in the environment of
// config: in local, on the Docker engine of this computer, or in an
// environment whose compose section sets host, on that server. In any
// other environment the settings would recreate the local containers.
func ComposeRuns(config project.Effective) bool {
	return config.Environment == project.LocalEnvironment || config.Compose != nil && config.Compose.Host != ""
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

// ComposeSecrets returns the commands that copy the secrets of
// compose.secrets to the server of compose.host, and the secret that each
// command reads on stdin, by its index. The values are read when the
// commands run; they never appear in the commands. It returns nothing for
// an environment without compose.secrets.
func ComposeSecrets(config project.Effective) ([]process.Command, map[int]SecretInput, error) {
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

	var commands []process.Command

	inputs := map[int]SecretInput{}

	for _, name := range names {
		// Validation allows no other names; the file name on the server
		// must stay in directory.
		if !project.ValidName(name) {
			return nil, nil, fmt.Errorf("invalid secret name %q for compose.secrets", name)
		}

		if err := CheckSecret(config, name); err != nil {
			return nil, nil, err
		}

		inputs[len(commands)] = SecretInput{Name: name, Path: path.Join(directory, name)}
		commands = append(commands, target.Host.WriteSecret(directory, name))
	}

	return append(commands, target.Host.PruneSecrets(directory, names)), inputs, nil
}

// ComposeStep plans a compose step of a workflow: "up" copies the secrets
// of compose.secrets, pulls the images and starts the containers in the
// background, "down" removes the containers, and "status" lists them.
// services limits up to those services, by target or service name.
func ComposeStep(config project.Effective, action string, services []string, imageTag string, variables ComposeVariables) ([]process.Command, map[int]SecretInput, error) {
	if !ComposeRuns(config) {
		return nil, nil, fmt.Errorf("compose steps run in local, or in an environment with compose.host; set environments.%s.compose.host to run Docker Compose on a server",
			config.Environment)
	}

	target, err := ComposeProject(config)

	if err != nil {
		return nil, nil, err
	}

	request := compose.Request{Project: target, Action: action, Variables: slices.Clone(variables.Shown), Inherited: variables.Inherited}

	var (
		commands []process.Command
		inputs   map[int]SecretInput
	)

	switch action {
	case "up":
		request.Action = "deploy"

		for _, service := range services {
			request.Services = append(request.Services, ComposeService(config, service))
		}

		if imageTag != "" && config.Compose.ImageTagVariable != "" {
			request.Variables = append(request.Variables, config.Compose.ImageTagVariable+"="+imageTag)
		}

		if commands, inputs, err = ComposeSecrets(config); err != nil {
			return nil, nil, err
		}
	case "down", "status":
	default:
		return nil, nil, fmt.Errorf("unknown Compose step %q", action)
	}

	planned, err := request.Plan(false)

	if err != nil {
		return nil, nil, err
	}

	return append(commands, planned...), inputs, nil
}
