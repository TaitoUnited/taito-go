package bridge

import (
	"cmp"
	"context"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/extension/remote"
	"github.com/TaitoUnited/taito-go/internal/project"
)

// WriteProjectEnvironment writes the source and NUL-terminated assignments
// for the Bash runtime. Values remain literal as Bash exports each field.
func WriteProjectEnvironment(out io.Writer, args []string) error {
	if len(args) != 2 {
		return errors.New("specify the project directory and environment")
	}

	config, file, err := loadProject(args[0], args[1])

	if errors.Is(err, os.ErrNotExist) {
		_, err = io.WriteString(out, "bash\x00ok\x00")
		return err
	}

	if err != nil {
		return err
	}

	// Without a legacy section, taito-config.sh still configures the 1.x
	// commands of a project that has one. A project with only taito.yaml
	// gets its environments and typed sections.
	if config.Legacy == nil {
		if _, err := os.Stat(filepath.Join(args[0], "taito-config.sh")); err == nil {
			_, err = io.WriteString(out, "bash\x00ok\x00")
			return err
		}

		config.Legacy = &project.LegacyConfig{}
	}

	if err := definedEnvironment(args[1], file); err != nil {
		return err
	}

	variables, err := config.BashVariables(file.Environments())

	if err != nil {
		return err
	}

	var reply strings.Builder

	reply.WriteString("yaml\x00")

	for _, name := range slices.Sorted(maps.Keys(variables)) {
		reply.WriteString(name + "=" + variables[name] + "\x00")
	}

	reply.WriteString("ok\x00")
	_, err = io.WriteString(out, reply.String())

	return err
}

// undefinedEnvironments are the environments that need no entry under
// environments: local is that of a command that names none, as is the
// empty name, and zone that of the zone commands, in a zone directory.
var undefinedEnvironments = []string{"", "local", project.ZoneEnvironment}

// definedEnvironment refuses an environment that taito.yaml does not
// define and that none of its patterns matches, such as pr-123 without a
// pr-* entry, when it defines some: the base configuration is that of
// another environment, so its database, state and domain would be wrong.
// A taito.yaml without environments has one configuration for all. zone
// needs no entry only in a zone directory, whose taito.yaml has a zone
// section: elsewhere the base configuration is not that of a zone.
func definedEnvironment(environment string, file project.File) error {
	if environment == project.ZoneEnvironment && !file.IsZone() && !file.Defines(environment) {
		return errors.New(
			"the environment zone is that of the zone commands, which run only in a zone directory, " +
				"whose taito.yaml has a zone section; select an environment of the project instead",
		)
	}

	keys := slices.Concat(file.Environments(), file.Patterns())

	if len(keys) == 0 || file.Defines(environment) ||
		slices.Contains(undefinedEnvironments, environment) {
		return nil
	}

	return project.UndefinedEnvironment(environment, slices.Sorted(slices.Values(keys)))
}

// loadProject resolves taito.yaml in directory for environment. An empty
// environment is local, as in the Go commands; a name that a pattern of
// taito.yaml matches, such as pr-123 for pr-*, resolves through it; and
// another environment that taito.yaml does not define gets the base
// configuration.
func loadProject(directory, environment string) (project.Effective, project.File, error) {
	// Remote plugins are fetched by the first command that resolves
	// taito.yaml: on the host in the project stage of the launcher, where
	// the user's git credentials and ssh agent work. The tools container
	// finds them in ~/.taito, which the launcher mounts. Every listed plugin
	// is fetched, also one whose environments leave out this one: resolving
	// and validating the configuration (the settings overrides of every
	// environment, the tasks a plugin owns) needs every manifest.
	cache := remote.NewCache(os.Stderr)
	file, err := project.LoadFileWith(filepath.Join(directory, project.ConfigName),
		project.LoadOptions{Plugins: cache.Locator(context.Background(), true)})

	if err != nil {
		return project.Effective{}, project.File{}, err
	}

	environment = cmp.Or(environment, project.LocalEnvironment)

	if !file.Defines(environment) {
		config, err := file.ResolveBase(environment)

		return config, file, err
	}

	config, err := file.Resolve(environment)

	return config, file, err
}

// projectPlugins returns the plugins of taito.yaml in the project directory
// that apply to environment.
func projectPlugins(directory, environment string) ([]project.Plugin, error) {
	if directory == "" {
		return nil, nil
	}

	config, _, err := loadProject(directory, environment)

	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}

	return config.Plugins, err
}
