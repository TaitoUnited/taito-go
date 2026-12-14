package ops

import (
	"fmt"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/plugins"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/secret"
)

// pluginStore returns the secret store of a plugin that a secret names in
// secrets.NAME.plugin.store: STORE, or PLUGIN/STORE, of the plugins that
// apply to the environment.
func (providers Providers) pluginStore(
	config project.Effective,
	alias string,
	ref *project.PluginSecret,
) (secret.ExtensionStore, error) {
	loaded, err := plugins.Load(config)

	if err != nil {
		return secret.ExtensionStore{}, err
	}

	owner, store, qualified := strings.Cut(ref.Store, "/")

	if !qualified {
		owner, store = "", ref.Store
	}

	var found []plugins.Plugin

	for _, plugin := range loaded {
		if _, ok := plugin.Manifest.Providers.SecretStore[store]; ok &&
			(owner == "" || owner == plugin.Name()) {
			found = append(found, plugin)
		}
	}

	switch len(found) {
	case 0:
		var stores []string

		for _, plugin := range loaded {
			for name := range plugin.Manifest.Providers.SecretStore {
				stores = append(stores, plugin.Name()+"/"+name)
			}
		}

		slices.Sort(stores)

		known := "no plugin of the environment has a secret store"

		if len(stores) > 0 {
			known = "the stores are " + strings.Join(stores, ", ")
		}

		return secret.ExtensionStore{}, fmt.Errorf(
			"secret %q: no plugin of %s in %s has the secret store %q; %s",
			alias,
			config.Path,
			config.Environment,
			ref.Store,
			known,
		)
	case 1:
	default:
		return secret.ExtensionStore{}, fmt.Errorf(
			"secret %q: plugins %s and %s both have the secret store %q; write it as PLUGIN/%s",
			alias,
			found[0].Name(),
			found[1].Name(),
			store,
			store,
		)
	}

	manifest := found[0].Manifest
	command := process.New(
		config.Directory,
		manifest.Resolve(manifest.Providers.SecretStore[store])...)
	command.Environment = []string{"TAITO_EXTENSION_DIR=" + manifest.Directory}

	return secret.ExtensionStore{
		Command:     command,
		Runner:      providers.Runner,
		Location:    ref.Location,
		Project:     config.ProjectName(),
		Environment: config.Environment,
	}, nil
}

// CheckPluginStore checks that a plugin of the environment has the store
// that the secret with the given alias names in secrets.NAME.plugin.
func CheckPluginStore(config project.Effective, alias string) error {
	ref := config.Secrets[alias]

	if ref.Plugin == nil {
		return nil
	}

	_, err := Providers{}.pluginStore(config, alias, ref.Plugin)

	return err
}
