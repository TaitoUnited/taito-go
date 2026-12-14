package ops

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/compose"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
)

// ComposeVariables are the variables that the compose commands add to the
// environment of Docker Compose, which interpolates the Compose files with
// them on every command.
type ComposeVariables struct {
	// Shown are the variables that the command computes for a project
	// with a legacy section, such as taito_env. Plans print them.
	Shown []string
	// Inherited are the variables section of the environment and the
	// TAITO_* values, and for a project with a legacy section the settings
	// that the compatibility runtime exports, with those of
	// taito-user-config.sh over them in local. Plans list their names and
	// leave their values out: legacy.variables may hold a local default
	// password.
	Inherited []string
	// UserConfig is the taito-user-config.sh whose assignments Inherited
	// holds, or "" when none applies, and UserVariables their names.
	UserConfig    string
	UserVariables []string
	// Notes are the lines of UserConfig that were not read, for a warning.
	Notes []project.ImportNote
}

// Production sets dockerfile to Dockerfile.build, as start --prod of the
// docker-compose plugin of Taito CLI 1.x did, so that Compose files that
// read ${dockerfile} build the production images.
func (variables *ComposeVariables) Production() {
	variables.Shown = slices.DeleteFunc(slices.Clone(variables.Shown), func(entry string) bool {
		return strings.HasPrefix(entry, "dockerfile=")
	})
	variables.Shown = append(variables.Shown, "dockerfile=Dockerfile.build")
}

// ComposeEnvironment returns the variables that Docker Compose gets for
// config: the variables section of the environment and the TAITO_* values
// (ProjectEnvironment), and for a taito.yaml that still has a legacy
// section those of LegacyComposeVariables under them, so that a name that
// both define has the value of the variables section.
func ComposeEnvironment(
	config project.Effective,
	environments []string,
) (ComposeVariables, error) {
	variables, err := LegacyComposeVariables(config, environments)

	if err != nil {
		return ComposeVariables{}, err
	}

	entries := ProjectEnvironment(config, "")
	defined := make(map[string]bool, len(entries))

	for _, entry := range entries {
		name, _, _ := strings.Cut(entry, "=")
		defined[name] = true
	}

	overridden := func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return defined[name]
	}

	variables.Shown = slices.DeleteFunc(variables.Shown, overridden)
	variables.Inherited = append(slices.DeleteFunc(variables.Inherited, overridden), entries...)

	return variables, nil
}

// LegacyComposeVariables returns the variables that Taito CLI 1.x gave Docker
// Compose, for a taito.yaml with a legacy section: the settings that the
// compatibility runtime exports for the environment (legacy.variables and the
// typed sections under their 1.x names), and taito_env, taito_target_env,
// the host user and dockerfile, which 1.x computed. Without a legacy section
// it returns none. environments are those that taito.yaml defines.
//
// The variables are those of the environment that the command resolved,
// local without --env, as in the compatibility runtime. In local, the
// literal assignments of the taito-user-config.sh of the project override
// them, as that file did in 1.x; on a server they do not apply, so that a
// deployment does not depend on the files of one developer.
func LegacyComposeVariables(
	config project.Effective,
	environments []string,
) (ComposeVariables, error) {
	if config.Legacy == nil {
		return ComposeVariables{}, nil
	}

	settings, err := config.BashVariables(environments)

	if err != nil {
		return ComposeVariables{}, err
	}

	var variables ComposeVariables

	if config.Environment == project.LocalEnvironment {
		path := filepath.Join(config.Directory, project.LegacyUserConfigName)
		user, err := project.ReadLegacyUserConfig(path)

		if err != nil {
			return ComposeVariables{}, err
		}

		for _, entry := range user.Variables {
			name, value, _ := strings.Cut(entry, "=")
			settings[name] = value
			variables.UserVariables = append(variables.UserVariables, name)
		}

		if len(user.Variables) > 0 || len(user.Notes) > 0 {
			variables.UserConfig, variables.Notes = path, user.Notes
		}

		slices.Sort(variables.UserVariables)
		variables.UserVariables = slices.Compact(variables.UserVariables)
	}

	for _, name := range slices.Sorted(maps.Keys(settings)) {
		variables.Inherited = append(variables.Inherited, name+"="+settings[name])
	}

	// The docker-compose plugin of 1.x set dockerfile for start, and
	// Dockerfile.build with --prod, which the compose commands do not have.
	// Compose interpolates it on every command. legacy.variables cannot set
	// it: the name has no underscore.
	variables.Shown = []string{
		"taito_env=" + config.Environment,
		"taito_target_env=" + config.Environment,
		"dockerfile=Dockerfile",
	}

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

	return append(commands, planned...), inputs, NewComposePreflight(config, request), nil
}
