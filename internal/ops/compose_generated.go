package ops

import (
	"cmp"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/cliname"
	"github.com/TaitoUnited/taito-go/internal/compose"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
	"go.yaml.in/yaml/v3"
)

// ComposeAdditions is what compose.services of an environment adds to the
// Compose project: the Compose file that Taito generates, and what Docker
// Compose needs to read it.
type ComposeAdditions struct {
	// Generated is the content of the file.
	Generated compose.Generated
	// File is the generated file, which exists while a command runs.
	File process.File
	// Files are the Compose files of the project that the generated file
	// is merged onto, relative to the project root: compose.files, or the
	// files that Docker Compose would find by itself, which it no longer
	// looks for when it gets a file by name.
	Files []string
	// SecretRefs are NAME=SECRET entries: the variables of the environment
	// of Docker Compose that the file reads, and the secrets whose values
	// they hold, for the commands that create containers.
	SecretRefs []string
}

// secretVariablePrefix starts the variable of Docker Compose that holds
// the value of a secret.
const secretVariablePrefix = project.TaitoPrefix + "SECRET_"

// composeDefaultFiles are the names that Docker Compose looks for when it
// gets no file, and those of the override file that it merges onto the
// first one it finds, each in the order of Docker Compose.
var composeDefaultFiles, composeOverrideFiles = []string{
	"compose.yaml", "compose.yml", "docker-compose.yml", "docker-compose.yaml",
}, []string{
	"compose.override.yml", "compose.override.yaml",
	"docker-compose.override.yml", "docker-compose.override.yaml",
}

// DefaultComposeFiles returns the files that Docker Compose reads in
// directory when it gets none: the first of its default names that
// exists, and the first override file next to it.
func DefaultComposeFiles(directory string) []string {
	var files []string

	for _, names := range [][]string{composeDefaultFiles, composeOverrideFiles} {
		for _, name := range names {
			if _, err := os.Stat(filepath.Join(directory, name)); err == nil {
				files = append(files, name)
				break
			}
		}

		if len(files) == 0 {
			return nil
		}
	}

	return files
}

// ComposeServicesApply tells whether compose.services of config takes
// effect: Docker Compose runs on this computer, not on the server of
// compose.host.
func ComposeServicesApply(config project.Effective) bool {
	return config.Compose != nil && len(config.Compose.Services) > 0 &&
		config.Compose.Host == "" && config.Environment == project.LocalEnvironment
}

// ComposeGenerated returns what Taito adds to the Compose project of
// config in a Compose file of its own, or nil when it adds nothing: the
// settings of compose.services, and in a linked git worktree the published
// ports of the worktree. It reads the Compose files of the project, and
// fails when they and compose.services set the same thing.
func ComposeGenerated(config project.Effective) (*ComposeAdditions, error) {
	services, moved := ComposeServicesApply(config), config.Worktree != nil && config.Compose != nil

	if !services && !moved {
		return nil, nil
	}

	var (
		generated compose.Generated
		refs      []string
		err       error
	)

	if services {
		if generated, refs, err = composeAdditions(config); err != nil {
			return nil, err
		}
	}

	needs := "compose.services"

	if !services {
		needs = "a stack in a git worktree"
	}

	files, read, err := composeFiles(config, needs)

	if err != nil {
		return nil, err
	}

	problems, err := generated.Overlap(read, func(service string) string {
		return "compose.services." + service
	})

	if err != nil {
		return nil, err
	}

	if len(problems) > 0 {
		return nil, fmt.Errorf(
			"compose.services of %s and the Compose files do not fit together:\n- %s",
			project.ConfigName, strings.Join(problems, "\n- "),
		)
	}

	name := "compose-" + config.Environment
	sources := []string{"compose.services of " + project.ConfigName}
	reason := "compose.services of " + project.ConfigName

	if moved {
		ports, err := worktreePorts(config, read)

		if err != nil {
			return nil, err
		}

		// addition returns the addition of a service, which it adds when
		// the service has none.
		addition := func(service string) *compose.Addition {
			index := slices.IndexFunc(generated.Services, func(addition compose.Addition) bool {
				return addition.Service == service
			})

			if index < 0 {
				generated.Services = append(generated.Services, compose.Addition{Service: service})
				index = len(generated.Services) - 1
			}

			return &generated.Services[index]
		}

		for _, service := range slices.Sorted(maps.Keys(ports)) {
			addition(service).Replace = ports[service].Entries
		}

		if err := shareServices(config, read, &generated, addition); err != nil {
			return nil, err
		}

		slices.SortFunc(generated.Services, func(a, b compose.Addition) int {
			return cmp.Compare(a.Service, b.Service)
		})

		if generated.Empty() {
			return nil, nil
		}

		worktree := fmt.Sprintf("the git worktree %s (instance %d)",
			config.Worktree.Name, config.Worktree.Instance)

		if config.Worktree.Stack {
			worktree = fmt.Sprintf("the stack that the git worktrees share (instance %d)",
				config.Worktree.Instance)
			name += "-" + config.Worktree.Name
		}

		reason, sources = reason+" and the ports of "+worktree, append(sources, worktree)

		if !services {
			reason, sources = "the ports of "+worktree, sources[1:]
		}
	}

	data, err := generated.YAML(fmt.Sprintf(
		"Generated by %s from %s for %s, and removed after the command.\n"+
			"It holds no secret values. Do not edit it: change %s instead.",
		cliname.Command, reason, config.Environment, project.ConfigName,
	))

	if err != nil {
		return nil, err
	}

	return &ComposeAdditions{
		Generated: generated,
		Files:     files,
		File: process.File{
			Path: filepath.Join(
				config.Directory,
				filepath.FromSlash(project.RenderedDirectory),
				name+".yaml",
			),
			Data:    data,
			Sources: sources,
			Parents: renderedParents,
			Root:    config.Directory,
		},
		SecretRefs: refs,
	}, nil
}

// shareServices changes the generated file of a worktree for the stack
// that it shares with the other worktrees: the worktree runs no container
// of a shared service, and its other services join the network of the
// shared stack, where the shared services answer by their names.
func shareServices(
	config project.Effective,
	read []compose.File,
	generated *compose.Generated,
	addition func(service string) *compose.Addition,
) error {
	shared := config.Worktree.Shared

	if shared == nil || config.Worktree.Stack {
		return nil
	}

	networks, err := compose.ServiceNetworks(read)

	if err != nil {
		return err
	}

	for _, service := range shared.Services {
		if _, found := networks[service]; !found {
			return fmt.Errorf(
				"compose.worktrees.shared names %q, which is not a service of the Compose files: "+
					"their services are %s",
				service, strings.Join(slices.Sorted(maps.Keys(networks)), ", "),
			)
		}
	}

	for _, service := range slices.Sorted(maps.Keys(networks)) {
		switch network := networks[service]; {
		case slices.Contains(shared.Services, service):
			// The ports are those of the shared stack.
			own := addition(service)
			own.Off, own.Replace, own.Ports = true, nil, nil
		case network.Mode:
			// A service with network_mode joins no network.
		case network.Named:
			addition(service).Networks = []string{sharedNetworkKey}
		default:
			addition(service).Networks = []string{"default", sharedNetworkKey}
		}
	}

	generated.Networks = []compose.ExternalNetwork{{Key: sharedNetworkKey, Name: shared.Network}}

	return nil
}

// composeFiles returns the Compose files of the project by name, relative
// to the project root, and those of them that exist, read. needs names
// what cannot do without the names, for the error.
func composeFiles(config project.Effective, needs string) ([]string, []compose.File, error) {
	files := config.Compose.Files

	if len(files) == 0 {
		// Compose would read the files of COMPOSE_FILE, which Taito cannot
		// put before its own file by name.
		if os.Getenv("COMPOSE_FILE") != "" || dotEnvSets(config.Directory, "COMPOSE_FILE") {
			return nil, nil, fmt.Errorf(
				"%s needs the Compose files by name, and COMPOSE_FILE selects them: "+
					"list them under compose.files", needs,
			)
		}

		if files = DefaultComposeFiles(config.Directory); len(files) == 0 {
			return nil, nil, fmt.Errorf(
				"%s needs the Compose files of the project, and %s has none of %s: "+
					"list them under compose.files",
				needs, config.Directory, strings.Join(composeDefaultFiles, ", "),
			)
		}
	}

	var read []compose.File

	for _, file := range files {
		data, err := os.ReadFile(filepath.Join(config.Directory, filepath.FromSlash(file)))

		// Docker Compose reports a file that is missing.
		if err == nil {
			read = append(read, compose.File{
				Name: file, Data: data,
				// Compose resolves paths against the directory of its
				// first file.
				Directory: filepath.Dir(
					filepath.Join(config.Directory, filepath.FromSlash(files[0])),
				),
			})
		}
	}

	return files, read, nil
}

// composeAdditions turns compose.services of config into the content of
// the generated file and the secrets that Docker Compose reads from its
// environment, as NAME=SECRET entries.
func composeAdditions(config project.Effective) (compose.Generated, []string, error) {
	var generated compose.Generated

	// variables holds the secret of each variable of Docker Compose, and
	// sources the top-level secrets, by name.
	variables := map[string]string{}
	sources := map[string]compose.SecretSource{}

	variable := func(alias string) (string, error) {
		name := secretVariablePrefix + project.TaitoDatabaseSegment(alias)

		if other, taken := variables[name]; taken && other != alias {
			return "", fmt.Errorf(
				"compose.services uses the secrets %s and %s, which both get the variable %s: rename one of them",
				other,
				alias,
				name,
			)
		}

		variables[name] = alias

		return name, nil
	}

	for _, name := range slices.Sorted(maps.Keys(config.Compose.Services)) {
		service := config.Compose.Services[name]
		addition := compose.Addition{Service: name}
		files := maps.Clone(service.SecretFiles)

		if service.Database != "" {
			secret, err := databaseAddition(config, name, service, &addition)

			if err != nil {
				return generated, nil, err
			}

			if secret != "" {
				if files == nil {
					files = map[string]string{}
				}

				if other, taken := files[secret]; taken && other != secret {
					return generated, nil, fmt.Errorf(
						"compose.services.%s.secretFiles gives the file %s the secret %s, and the database %s "+
							"needs that file name for the password of its user: rename the file",
						name,
						secret,
						other,
						service.Database,
					)
				}

				files[secret] = secret
			}
		}

		for _, file := range slices.Sorted(maps.Keys(files)) {
			alias := files[file]

			if err := CheckSecret(config, alias); err != nil {
				return generated, nil, err
			}

			source := compose.SecretSource{Name: alias}

			if store := config.Secrets[alias].File; store != nil {
				source.File = filepath.Join(config.Directory, filepath.FromSlash(store.Path))
			} else {
				held, err := variable(alias)

				if err != nil {
					return generated, nil, err
				}

				source.Variable = held
			}

			sources[alias] = source
			addition.Secrets = append(
				addition.Secrets,
				compose.ServiceSecret{Source: alias, Target: file},
			)
		}

		for _, target := range slices.Sorted(maps.Keys(service.SecretRefs)) {
			alias := service.SecretRefs[target]

			if err := CheckSecret(config, alias); err != nil {
				return generated, nil, err
			}

			if _, set := addition.Environment[target]; set {
				return generated, nil, fmt.Errorf(
					"compose.services.%s.secretRefs sets %s, which the database %s sets for its image: "+
						"remove it, or set databaseVariables to false",
					name,
					target,
					service.Database,
				)
			}

			held, err := variable(alias)

			if err != nil {
				return generated, nil, err
			}

			if addition.SecretEnvironment == nil {
				addition.SecretEnvironment = map[string]string{}
			}

			addition.SecretEnvironment[target] = held
		}

		if len(addition.Ports)+len(addition.Environment)+len(addition.SecretEnvironment)+
			len(addition.Secrets) > 0 {
			generated.Services = append(generated.Services, addition)
		}
	}

	for _, alias := range slices.Sorted(maps.Keys(sources)) {
		generated.Secrets = append(generated.Secrets, sources[alias])
	}

	refs := make([]string, 0, len(variables))

	for _, name := range slices.Sorted(maps.Keys(variables)) {
		refs = append(refs, name+"="+variables[name])
	}

	return generated, refs, nil
}

// databaseAddition adds the published port of the database that service
// runs to addition, and the variables of its image. It returns the secret
// of the password that the image reads as a file, or "".
func databaseAddition(
	config project.Effective,
	name string,
	service project.ComposeService,
	addition *compose.Addition,
) (string, error) {
	db, found := config.Databases[service.Database]

	if !found {
		return "", fmt.Errorf("compose.services.%s.database refers to unknown database %q",
			name, service.Database)
	}

	if db.Remote() {
		return "", fmt.Errorf(
			"compose.services.%s.database names %q, which is not on this computer in %s: "+
				"its host is %s%s; give %s a database of its own under environments.%s.databases",
			name, service.Database, config.Environment, db.Host,
			map[bool]string{true: ", through " + db.RemoteProxy()}[db.RemoteProxy() != ""],
			config.Environment, config.Environment,
		)
	}

	// With a local proxy, port is the port inside the network of the
	// database, and the proxy the published one. Without one, port is the
	// published port, and the container listens on that of its dialect.
	_, published := db.ClientEndpoint()
	target := project.Database{Dialect: db.Dialect}.TCPPort()

	if db.Proxy != nil && db.Proxy.Local != nil {
		target = db.TCPPort()
	}

	addition.Ports = []compose.Port{{Published: published, Target: target}}

	if !service.SetsDatabaseVariables() {
		return "", nil
	}

	user := db.ConnectionUser()
	secret := db.PasswordSecret

	if role, known := db.Role(user); known && secret == "" && db.PasswordEnv == "" {
		_, secret = role.Password()
	}

	file := func(alias string) string { return compose.SecretsDirectory + "/" + alias }

	if db.Dialect != "mysql" {
		addition.Environment = map[string]string{"POSTGRES_DB": db.Name, "POSTGRES_USER": user}

		if secret != "" {
			addition.Environment["POSTGRES_PASSWORD_FILE"] = file(secret)
		}

		return secret, nil
	}

	// The image creates root by itself and refuses it as MYSQL_USER.
	addition.Environment = map[string]string{"MYSQL_DATABASE": db.Name}

	switch {
	case user != "root":
		addition.Environment["MYSQL_USER"] = user

		if secret != "" {
			addition.Environment["MYSQL_PASSWORD_FILE"] = file(secret)
		}
	case secret != "":
		addition.Environment["MYSQL_ROOT_PASSWORD_FILE"] = file(secret)
	}

	return secret, nil
}

// ComposeServiceNotes describes what compose.services adds to each
// service, for plans and config explain, without any value of a secret.
func ComposeServiceNotes(additions *ComposeAdditions) []string {
	if additions == nil {
		return nil
	}

	var notes []string

	for _, addition := range additions.Generated.Services {
		var parts []string

		if addition.Off {
			notes = append(
				notes,
				addition.Service+": runs in the stack that the git worktrees share",
			)

			continue
		}

		for _, port := range addition.Replace {
			if text, err := yaml.Marshal(port); err == nil {
				parts = append(parts, "port "+strings.Join(strings.Fields(
					strings.NewReplacer("\"", "", "\n", " ").Replace(string(text))), " "))
			}
		}

		for _, port := range addition.Ports {
			parts = append(parts, fmt.Sprintf("port %s:%d → %d",
				compose.LoopbackAddress, port.Published, port.Target))
		}

		if names := slices.Sorted(maps.Keys(addition.Environment)); len(names) > 0 {
			parts = append(parts, "variables "+strings.Join(names, ", "))
		}

		for _, secret := range addition.Secrets {
			parts = append(parts, fmt.Sprintf("secret file %s/%s ← %s",
				compose.SecretsDirectory, secret.Target, secret.Source))
		}

		for _, name := range slices.Sorted(maps.Keys(addition.SecretEnvironment)) {
			held := addition.SecretEnvironment[name]

			for _, entry := range additions.SecretRefs {
				if variable, alias, _ := strings.Cut(entry, "="); variable == held {
					parts = append(parts, "secret ref "+name+" → "+alias)
				}
			}
		}

		// A service that only joins the network of the shared stack.
		if len(parts) == 0 {
			continue
		}

		notes = append(notes, cmp.Or(addition.Service, "?")+": "+strings.Join(parts, "; "))
	}

	return notes
}

// dotEnvSets tells whether the .env file of directory, which Docker
// Compose reads its own settings from, sets name.
func dotEnvSets(directory, name string) bool {
	data, err := os.ReadFile(filepath.Join(directory, ".env"))

	if err != nil {
		return false
	}

	for line := range strings.Lines(string(data)) {
		key, value, assigned := strings.Cut(strings.TrimSpace(line), "=")

		if assigned && strings.TrimSpace(key) == name && strings.TrimSpace(value) != "" {
			return true
		}
	}

	return false
}
