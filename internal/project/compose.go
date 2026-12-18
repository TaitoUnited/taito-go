package project

import (
	"errors"
	"fmt"
	"maps"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/TaitoUnited/taito-go/internal/compose"
)

var composeProjectName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// composeHostPattern is the shape of compose.host for the schema;
// compose.ParseHost checks it fully.
var composeHostPattern = regexp.MustCompile(`^ssh://\S+$`)

// hostPathPattern is an absolute path on a server, without whitespace and
// without a backslash, which the login shells of servers do not read alike
// inside quotes.
var hostPathPattern = regexp.MustCompile(`^/[^\s\\]*$`)

// Compose is the Docker Compose project of the compose commands.
type Compose struct {
	// ProjectName is the Compose project name.
	ProjectName string `yaml:"projectName" schema:"pattern=composeProject" default:"chosen by Docker Compose: COMPOSE_PROJECT_NAME or the directory name"`
	// Files are the Compose files, relative to the project root.
	Files []string `yaml:"files" schema:"items=relativePath" default:"compose.yaml or docker-compose.yml, found by Docker Compose"`
	// Targets maps target names to Compose service names. Other names are
	// used as service names as is.
	Targets map[string]string `yaml:"targets" schema:"keys=name,values=name"`
	// Host is the Docker engine of a server that the environment runs on,
	// as `ssh://[USER@]HOST[:PORT]`. The `taito-go compose` commands and the
	// `compose` steps of workflows of the environment run Docker Compose on
	// this computer against that engine, over SSH with your own `ssh`, keys
	// and `~/.ssh/config`. It overrides `DOCKER_HOST` and the Docker context.
	// Set it under `environments.ENV.compose` only: `local` and the base
	// settings, which `local` runs, always use the Docker engine of this
	// computer.
	Host string `yaml:"host" schema:"pattern=composeHost" default:"the Docker engine of this computer"`
	// ImageTagVariable is the variable that gets the `--image-tag` of
	// `taito-go deploy` and the `taito-go environment` commands in the environment
	// of Docker Compose, for the `up` steps of workflows. Compose files read
	// it as `${NAME}`, such as `image: registry.example.com/app:${IMAGE_TAG}`.
	ImageTagVariable string `yaml:"imageTagVariable" schema:"pattern=variable"`
	// Secrets copies secrets of the environment to files on the server of
	// `host`, which the Compose files mount. It requires `host`.
	Secrets *ComposeSecrets `yaml:"secrets"`
	// Registry gives the Docker engine of `host` the credentials of a
	// private registry for the pulls of `taito-go deploy` and of the
	// `taito-go compose` commands that start containers. Compose sends the
	// credentials of this computer with each pull, so you need it only when
	// `docker login` on this computer is not an option, such as when the
	// password is a secret of the environment. It requires `host`.
	Registry *ComposeRegistry `yaml:"registry"`
	// Services gives services of the Compose files settings from
	// `taito.yaml`, by service name, so that the Compose files do not
	// repeat them: secrets as files or environment variables, and the
	// published port and image variables of a database. Taito writes them
	// to a Compose file of its own, which it passes to Docker Compose after
	// the files of `files` while a command runs. A service without an
	// entry is left as the Compose files define it. It applies in `local`;
	// an environment with `host` does not use it.
	Services map[string]ComposeService `yaml:"services" schema:"keys=name"`
	// Worktrees sets how the local stack runs in a linked git worktree
	// (`git worktree add`). There Taito gives the stack a Compose project
	// name, published ports, local database ports and local links of its
	// own, so that it runs next to the stacks of the main checkout and of
	// the other worktrees. The main checkout is not changed.
	Worktrees *ComposeWorktrees `yaml:"worktrees"`
}

// ComposeWorktrees are the settings of the local stack in a linked git
// worktree.
type ComposeWorktrees struct {
	// Enabled set to `false` runs every worktree with the names and ports
	// of the main checkout, as if it were the main checkout: only one of
	// them can run at a time.
	Enabled *bool `yaml:"enabled" default:"true"`
	// PortStep is the distance between the ports of two worktrees: the
	// worktree with the number N publishes each port at its number in the
	// main checkout plus N times `portStep`.
	PortStep int `yaml:"portStep" schema:"min=1,max=10000" default:"100"`
	// Shared names services of the Compose files that run once for every
	// worktree, in a Compose project of their own, such as a database
	// server. A worktree does not start its own container of a shared
	// service: its other services reach the shared one by the same name.
	// Each worktree gets a database of its own on a shared PostgreSQL
	// server, named after the database and the worktree, such as
	// `shop__fix_login`, so the migrations of the worktrees stay apart. The
	// main checkout keeps its own containers.
	Shared []string `yaml:"shared" schema:"items=name,unique" default:"none: each worktree runs every service"`
}

// DefaultPortStep is the default of compose.worktrees.portStep.
const DefaultPortStep = 100

// WorktreesEnabled tells whether a linked worktree gets a local stack of
// its own.
func (config *Compose) WorktreesEnabled() bool {
	return config != nil &&
		(config.Worktrees == nil || config.Worktrees.Enabled == nil || *config.Worktrees.Enabled)
}

// SharedServices are the Compose services that the worktrees share.
func (config *Compose) SharedServices() []string {
	if config == nil || config.Worktrees == nil {
		return nil
	}

	return config.Worktrees.Shared
}

// PortStep is the distance between the ports of two worktrees.
func (config *Compose) PortStep() int {
	if config == nil || config.Worktrees == nil || config.Worktrees.PortStep == 0 {
		return DefaultPortStep
	}

	return config.Worktrees.PortStep
}

// ComposeService is what Taito adds to one service of the Compose files.
type ComposeService struct {
	// SecretFiles maps file names, of letters, digits, `.`, `_` and `-`,
	// to names of secrets. The container gets each as the file
	// `/run/secrets/FILE`. A secret of a `file` store is mounted from its
	// file; Taito reads any other secret from its store when a command
	// creates containers, and Docker Compose writes it into the container.
	SecretFiles map[string]string `yaml:"secretFiles" schema:"keys=name,values=name"`
	// SecretRefs maps environment variables of the container to names of
	// secrets, whose values Taito reads from their store when a command
	// creates containers. Anyone who may inspect the container can read
	// an environment variable; prefer `secretFiles`.
	SecretRefs map[string]string `yaml:"secretRefs" schema:"keys=variable,values=name"`
	// Database names the database under `databases` that the service
	// runs. Taito publishes its port on `127.0.0.1`: the port of
	// `proxy.local`, or else `port`, which the database commands connect
	// to.
	Database string `yaml:"database" schema:"pattern=name"`
	// DatabaseVariables sets the variables of the official `postgres`,
	// `mysql` and `mariadb` images for the database of `database`: its
	// name, the user of database connections and, when the password of
	// that user is a secret, the file of the password. Set it to `false`
	// for another image, or to keep the variables in the Compose file.
	DatabaseVariables *bool `yaml:"databaseVariables" default:"true"`
}

// SetsDatabaseVariables tells whether Taito sets the image variables of
// the database of the service.
func (service ComposeService) SetsDatabaseVariables() bool {
	return service.Database != "" &&
		(service.DatabaseVariables == nil || *service.DatabaseVariables)
}

// ComposeRegistry is a private registry that the server of a Compose
// environment pulls images from.
type ComposeRegistry struct {
	// Server is the host of the registry, with its port if any, as the
	// image names of the Compose files start with it, such as
	// `registry.example.com` or `europe-north1-docker.pkg.dev`.
	Server string `yaml:"server" schema:"required,pattern=registryServer"`
	// Username is the user of the registry, such as `_json_key` for a
	// Google service account key.
	Username string `yaml:"username" schema:"required"`
	// PasswordSecret is the secret under `secrets` that holds the password
	// or token. Taito reads it before the docker calls of a command and
	// writes it, for them only, to a Docker configuration that it removes
	// afterwards; it never appears in arguments, plans or logs.
	PasswordSecret string `yaml:"passwordSecret" schema:"required,pattern=name"`
}

// ComposeSecrets are the secrets that Taito copies to the server of a
// Compose environment.
type ComposeSecrets struct {
	// Directory is an absolute path on the server, such as
	// `/srv/acme/secrets`. Taito writes each secret to `DIRECTORY/NAME`,
	// where NAME is its name under `secrets`, as the SSH user of `host`, with
	// mode 0600 in a directory with mode 0700.
	Directory string `yaml:"directory" schema:"required,pattern=hostPath"`
	// Names are the secrets of `secrets` to copy.
	Names []string `yaml:"names" schema:"items=name,unique" default:"every secret of the environment"`
	// Group lets a group of the server read the secrets, such as a group
	// whose ID is that of the user that a container runs as: the files get
	// mode 0640 and the directory mode 0750, both owned by the group. The
	// SSH user must be a member of the group. Nobody else may read them.
	Group string `yaml:"group" schema:"pattern=secretGroup" default:"none: only the SSH user may read them"`
}

// SecretNames returns the names of the secrets that Taito copies to the
// server, sorted, from secrets, the secrets of the environment.
func (config *ComposeSecrets) SecretNames(secrets map[string]Secret) []string {
	if len(config.Names) > 0 {
		return slices.Sorted(slices.Values(config.Names))
	}

	return slices.Sorted(maps.Keys(secrets))
}

func (config *Compose) validate() error {
	if config == nil {
		return nil
	}

	var problems []error

	if config.ProjectName != "" && !composeProjectName.MatchString(config.ProjectName) {
		problem := errors.New(
			"compose.projectName must begin with a lowercase letter or digit and use lowercase letters, digits, underscores, or hyphens",
		)
		problems = append(problems, entry(problem, "compose", "projectName"))
	}

	for _, file := range config.Files {
		if !filepath.IsLocal(file) || strings.ContainsRune(file, 0) {
			problem := fmt.Errorf(
				"compose.files entry %q must be a path relative to the project root",
				file,
			)
			problems = append(problems, entry(problem, "compose", "files"))
		}
	}

	for _, alias := range slices.Sorted(maps.Keys(config.Targets)) {
		if !ValidName(alias) || !ValidName(config.Targets[alias]) {
			problem := fmt.Errorf(
				"compose.targets entry %q must map a target name to a Compose service name using letters, digits, dots, underscores, or hyphens and starting with a letter or digit",
				alias,
			)
			problems = append(problems, entry(problem, "compose", "targets", alias))
		}
	}

	if config.Host != "" {
		if _, err := compose.ParseHost(config.Host); err != nil {
			problems = append(
				problems,
				entry(fmt.Errorf("compose.host %w", err), "compose", "host"),
			)
		}
	}

	if step := config.PortStep(); step < 1 || step > 10000 {
		problems = append(problems, entry(
			errors.New("compose.worktrees.portStep must be from 1 to 10000"),
			"compose", "worktrees", "portStep",
		))
	}

	if config.ImageTagVariable != "" &&
		!environmentVariableName.MatchString(config.ImageTagVariable) {
		problem := fmt.Errorf("compose.imageTagVariable %q must be an environment variable name",
			config.ImageTagVariable)
		problems = append(problems, entry(problem, "compose", "imageTagVariable"))
	}

	if secrets := config.Secrets; secrets != nil {
		if !hostPathPattern.MatchString(secrets.Directory) ||
			path.Clean(secrets.Directory) != secrets.Directory ||
			secrets.Directory == "/" {
			problem := fmt.Errorf(
				"compose.secrets.directory %q must be an absolute path on the server, without whitespace or \\, such as /srv/app/secrets",
				secrets.Directory,
			)
			problems = append(problems, entry(problem, "compose", "secrets", "directory"))
		}

		if config.Host == "" {
			problem := errors.New(
				"compose.secrets needs compose.host: Taito copies the secrets to the server of the environment",
			)
			problems = append(problems, entry(problem, "compose", "secrets"))
		}

		if err := (compose.SecretAccess{Group: secrets.Group}).Validate(); err != nil {
			problems = append(
				problems,
				entry(fmt.Errorf("compose.secrets.%w", err), "compose", "secrets", "group"),
			)
		}
	}

	for _, name := range slices.Sorted(maps.Keys(config.Services)) {
		problems = append(problems, config.Services[name].validate(name)...)
	}

	if registry := config.Registry; registry != nil {
		if err := compose.ValidateRegistryServer(registry.Server); err != nil {
			problems = append(
				problems,
				entry(fmt.Errorf("compose.registry.%w", err), "compose", "registry", "server"),
			)
		}

		if err := compose.ValidateRegistryUsername(registry.Username); err != nil {
			problems = append(
				problems,
				entry(fmt.Errorf("compose.registry.%w", err), "compose", "registry", "username"),
			)
		}

		if config.Host == "" {
			problem := errors.New(
				"compose.registry needs compose.host: the credentials are for the pulls of the server of the environment",
			)
			problems = append(problems, entry(problem, "compose", "registry"))
		}
	}

	return errors.Join(problems...)
}

// validate checks the names of the settings of the service name.
func (service ComposeService) validate(name string) []error {
	var problems []error

	if !ValidName(name) {
		problem := fmt.Errorf(
			"compose.services entry %q must be a Compose service name using letters, digits, dots, underscores, or hyphens and starting with a letter or digit",
			name,
		)

		return []error{entry(problem, "compose", "services", name)}
	}

	for _, file := range slices.Sorted(maps.Keys(service.SecretFiles)) {
		if !ValidName(file) || !ValidName(service.SecretFiles[file]) {
			problem := fmt.Errorf(
				"compose.services.%s needs a plain file name and a secret name in secretFiles entry %q",
				name,
				file,
			)
			problems = append(
				problems,
				entry(problem, "compose", "services", name, "secretFiles", file),
			)
		}
	}

	for _, variable := range slices.Sorted(maps.Keys(service.SecretRefs)) {
		path := []string{"compose", "services", name, "secretRefs", variable}

		if !ValidName(service.SecretRefs[variable]) {
			problem := fmt.Errorf(
				"compose.services.%s needs a secret name in secretRefs entry %q",
				name,
				variable,
			)
			problems = append(problems, entry(problem, path...))
		}

		if !environmentVariableName.MatchString(variable) {
			problem := fmt.Errorf(
				"compose.services.%s.secretRefs entry %q must be an environment variable name",
				name,
				variable,
			)
			problems = append(problems, entry(problem, path...))
		}
	}

	if service.Database != "" && !ValidName(service.Database) {
		problem := fmt.Errorf(
			"compose.services.%s.database %q must be the name of a database",
			name,
			service.Database,
		)
		problems = append(problems, entry(problem, "compose", "services", name, "database"))
	}

	if service.DatabaseVariables != nil && service.Database == "" {
		problem := fmt.Errorf(
			"compose.services.%s.databaseVariables needs database, the database that the service runs",
			name,
		)
		problems = append(
			problems,
			entry(problem, "compose", "services", name, "databaseVariables"),
		)
	}

	return problems
}

// validateComposeEnvironment checks the parts of the compose section that
// depend on the environment: environment is "" for the base settings.
// Only an environment other than local may set compose.host, and the
// secrets that compose.secrets names must exist in it.
func (config config) validateComposeEnvironment(environment string) error {
	if config.Compose == nil {
		return nil
	}

	var problems []error

	switch {
	case config.Compose.Host == "":
	case environment == "":
		problem := errors.New(
			"set compose.host under environments.ENV.compose, not in the base settings: local runs the base settings, and always uses the Docker engine of this computer",
		)
		problems = append(problems, entry(problem, "compose", "host"))
	case environment == LocalEnvironment:
		problem := errors.New(
			"compose.host cannot be set for local, which always uses the Docker engine of this computer; set it under another environment",
		)
		problems = append(problems, entry(problem, "compose", "host"))
	}

	if secrets := config.Compose.Secrets; secrets != nil {
		seen := map[string]bool{}

		for _, name := range secrets.Names {
			switch _, found := config.Secrets[name]; {
			case seen[name]:
				problem := fmt.Errorf("compose.secrets.names lists %q more than once", name)
				problems = append(problems, entry(problem, "compose", "secrets", "names"))
			case !found:
				problem := fmt.Errorf("compose.secrets.names refers to unknown secret %q", name)
				problems = append(problems, entry(problem, "compose", "secrets", "names"))
			}

			seen[name] = true
		}
	}

	problems = append(problems, config.validateComposeServices()...)

	if registry := config.Compose.Registry; registry != nil && registry.PasswordSecret != "" {
		if _, found := config.Secrets[registry.PasswordSecret]; !found {
			problem := fmt.Errorf("compose.registry.passwordSecret refers to unknown secret %q",
				registry.PasswordSecret)
			problems = append(problems, entry(problem, "compose", "registry", "passwordSecret"))
		}
	}

	return errors.Join(problems...)
}

// ComposeWarnings returns a warning for each environment other than local
// whose own settings have a compose section, while the environment has
// no compose.host: the compose commands and steps refuse such an
// environment, so that the section has no effect.
func (file File) ComposeWarnings() []string {
	var warnings []string

	// A pattern, such as pr-*, is checked with a name that it matches.
	for _, sample := range file.Samples("") {
		name := sample.Entry
		overlay := dereference(file.environments[name])

		if name == LocalEnvironment || overlay == nil || overlay.Kind != yaml.MappingNode {
			continue
		}

		index := keyIndex(overlay, "compose")

		if index < 0 || isNull(dereference(overlay.Content[index+1])) {
			continue
		}

		if config, err := file.Resolve(
			sample.Name,
		); err == nil &&
			(config.Compose == nil || config.Compose.Host == "") {
			warnings = append(
				warnings,
				fmt.Sprintf(
					"environments.%s.compose has no effect without compose.host: the compose commands "+
						"and steps run in local, or on the server of an environment with compose.host; set environments.%s.compose.host, "+
						"or remove the section",
					name,
					name,
				),
			)
		}
	}

	return warnings
}

// validateComposeServices checks that the secrets and databases that
// compose.services names exist in the environment, and that one service
// runs a database.
func (config config) validateComposeServices() []error {
	var problems []error

	runs := map[string]string{}

	for _, name := range slices.Sorted(maps.Keys(config.Compose.Services)) {
		service := config.Compose.Services[name]

		for _, file := range slices.Sorted(maps.Keys(service.SecretFiles)) {
			if alias := service.SecretFiles[file]; !config.hasSecret(alias) {
				problem := fmt.Errorf(
					"compose.services.%s refers to unknown secret %q for the file %s",
					name, alias, file,
				)
				problems = append(
					problems,
					entry(problem, "compose", "services", name, "secretFiles", file),
				)
			}
		}

		for _, variable := range slices.Sorted(maps.Keys(service.SecretRefs)) {
			path := []string{"compose", "services", name, "secretRefs", variable}

			if alias := service.SecretRefs[variable]; !config.hasSecret(alias) {
				problem := fmt.Errorf(
					"compose.services.%s refers to unknown secret %q for %s",
					name, alias, variable,
				)
				problems = append(problems, entry(problem, path...))
			}
		}

		if service.Database == "" {
			continue
		}

		path := []string{"compose", "services", name, "database"}

		if _, found := config.Databases[service.Database]; !found {
			problem := fmt.Errorf(
				"compose.services.%s.database refers to unknown database %q",
				name, service.Database,
			)
			problems = append(problems, entry(problem, path...))
		}

		if other, taken := runs[service.Database]; taken {
			problem := fmt.Errorf(
				"compose.services.%s.database names %q, which the service %s runs already",
				name, service.Database, other,
			)
			problems = append(problems, entry(problem, path...))
		}

		runs[service.Database] = name
	}

	return problems
}

func (config config) hasSecret(alias string) bool {
	_, found := config.Secrets[alias]

	return found
}
