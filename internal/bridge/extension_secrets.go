package bridge

import (
	"cmp"
	"fmt"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/extension"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/secret"
)

// secretStoreItem prefixes the items of the secret stores of a manifest:
// providers/secretStore/NAME.
const secretStoreItem = "providers/secretStore/"

// extensionStoreProvider names the secret store NAME of a manifest as a
// secret provider.
func extensionStoreProvider(manifest *extension.Manifest, name string) string {
	return extensionRef(manifest, secretStoreItem+name)
}

// extensionSecretSteps are the secret steps of an extension's secret store,
// like those of the built-in secret plugins.
func extensionSecretSteps(manifest *extension.Manifest, name string) []commandStep {
	plugin, provider := manifest.Name, extensionStoreProvider(manifest, name)
	label := secretProviderLabel(provider)

	return []commandStep{
		{"", fetchStep(plugin, provider, 50, 0)},
		{"env-apply", saveStep(plugin, provider, 30, "Save changed secrets to "+label, 0)},
		{
			"env-destroy",
			deleteStep(
				plugin,
				provider,
				60,
				"Delete secrets of namespace ${taito_namespace} from "+label,
				0,
			),
		},
		{"secret-export", exportStep(plugin, provider, 60, 0)},
		{
			"secret-rotate",
			saveStep(plugin, provider, 60, "Save newly created secrets to "+label, 0),
		},
		{"secret-show", showStep(plugin, provider, 60, 0)},
	}
}

func providerEntry(manifest *extension.Manifest, name string, added commandStep) planEntry {
	command := added.command

	if command == "" {
		command = "*"
	}

	step := added.step
	ref := extensionRef(manifest, secretStoreItem+name+"/"+command+"/"+step.Name)

	return planEntry{
		Step:   &step,
		Path:   ref,
		Plugin: step.Plugin,
		Phase:  step.Phase,
		Order:  step.Order,
		Key:    ref,
	}
}

// openExtensionStore opens the secret store of an extension provider.
func (store secretStore) openExtensionStore() (secret.Store, error) {
	manifest, item, err := readExtensionRef(store.provider)

	if err != nil {
		return nil, err
	}

	name := strings.TrimPrefix(item, secretStoreItem)
	line, ok := manifest.Providers.SecretStore[name]

	if !ok {
		return nil, fmt.Errorf("%s has no secret store %q", manifest.Path, name)
	}

	step := store.step
	command := process.New(
		cmp.Or(step.getenv("taito_project_path"), "."),
		manifest.Resolve(line)...)
	command.Environment = []string{"TAITO_EXTENSION_DIR=" + manifest.Directory}

	return secret.ExtensionStore{
		Command: command, Runner: step.runner, Location: store.location,
		Project: step.getenv("taito_project"), Environment: step.getenv("taito_env"),
	}, nil
}
