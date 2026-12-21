package project

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
)

// What the check of a migration reads of the Bash configuration, with
// the code that the migration converts it with.

// BashSecretStores returns where the Bash version kept each secret of an
// environment, by the name of the secret in taito.yaml, as SecretStore
// describes a store, or "" for a secret whose store the migration cannot
// tell. variables are the settings of taito-config.sh for the environment.
func BashSecretStores(environment string, variables map[string]string) map[string]string {
	m := &migrator{notes: map[[3]string]map[string]bool{}, cleanMode: true}
	stores := map[string]string{}
	mapping := m.secrets(environment, variables, pluginList(variables))

	for _, alias := range mapping.aliases {
		entry, _ := mapping.sections[alias].(section)

		for _, store := range []string{"google", "aws", "file", "kubernetes"} {
			settings, found := entry[store].(map[string]any)

			if !found {
				continue
			}

			switch store {
			case "google":
				stores[alias] = fmt.Sprintf("google:%v/%v", settings["project"], settings["name"])
			case "aws":
				parameterStore, _ := settings["parameterStore"].(bool)
				profile, _ := settings["profile"].(string)
				stores[alias] = awsStore(
					parameterStore, fmt.Sprint(settings["region"]), profile,
					fmt.Sprint(settings["name"]),
				)
			case "file":
				stores[alias] = fmt.Sprintf("file:%v", settings["path"])
			case "kubernetes":
				namespace, _ := settings["namespace"].(string)
				stores[alias] = kubernetesStore(
					namespace, fmt.Sprint(settings["name"]), fmt.Sprint(settings["key"]),
				)
			}
		}
	}

	for _, secret := range legacySecrets(environment, variables) {
		alias := secret.alias(
			variables["taito_project"],
			firstNonEmpty(variables["taito_env"], environment),
		)

		if _, found := stores[alias]; !found {
			stores[alias] = ""
		}
	}

	return stores
}

// awsStore describes a secret of AWS by all that selects it: the service,
// Secrets Manager or the SSM Parameter Store, the region, the profile of
// the credentials when one is set, and the name.
func awsStore(parameterStore bool, region, profile, name string) string {
	service := "aws"

	if parameterStore {
		service = "aws-ssm"
	}

	if profile != "" {
		region += "@" + profile
	}

	return fmt.Sprintf("%s:%s/%s", service, region, name)
}

// kubernetesStore describes a key of a Kubernetes secret, with the
// namespace of a secret that sets its own.
func kubernetesStore(namespace, name, key string) string {
	if namespace != "" {
		return fmt.Sprintf("kubernetes:%s/%s/%s", namespace, name, key)
	}

	return fmt.Sprintf("kubernetes:%s/%s", name, key)
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}

	return ""
}

// SecretStore describes where a secret of taito.yaml is kept, such as
// google:PROJECT/NAME, for comparing it with BashSecretStores.
func SecretStore(secret Secret) string {
	switch {
	case secret.Google != nil:
		return fmt.Sprintf("google:%s/%s", secret.Google.Project, secret.Google.Name)
	case secret.AWS != nil:
		return awsStore(
			secret.AWS.ParameterStore, secret.AWS.Region, secret.AWS.Profile, secret.AWS.Name)
	case secret.File != nil:
		return "file:" + secret.File.Path
	case secret.Kubernetes != nil:
		return kubernetesStore(
			secret.Kubernetes.Namespace, secret.Kubernetes.Name, secret.Kubernetes.Key,
		)
	case secret.Plugin != nil:
		return "plugin"
	}

	return ""
}

// SameMigratedLinks tells whether the link_urls that the links of
// taito.yaml stand for match those of taito-config.sh, but for the
// placeholders of the descriptions.
func SameMigratedLinks(exported, original string) bool { return sameLinkURLs(exported, original) }

// MigratedSettings returns the settings of the Bash version that the
// typed sections of config stand for: the db_ALIAS_ settings of the
// databases, link_urls, and the settings of the kubernetes, cloudRun and
// zone sections.
func MigratedSettings(config Effective) (map[string]string, error) {
	settings, err := config.bashVariables(nil)

	for _, name := range []string{
		"taito_version", "taito_plugins", "taito_project", "taito_databases",
		"TAITO_GO_KUBE_CONTEXT", "TAITO_GO_KUBE_NAMESPACE",
	} {
		delete(settings, name)
	}

	return settings, err
}

// TerraformModuleFacts is what the check of a migration reads of the
// files of a Terraform module.
type TerraformModuleFacts struct {
	// Variables are the input variables that the module declares.
	Variables []string
	// Backend are the backend settings that the Bash version rendered for
	// the module from its template, or nil without a template.
	Backend map[string]string
}

// BashTerraformModule reads the module in directory, relative to the
// project in root, with the settings of taito-config.sh.
func BashTerraformModule(root, directory string, settings map[string]string) TerraformModuleFacts {
	modules := terraformModules(root)
	module, found := modules[filepath.Base(directory)]

	if !found || module.directory != filepath.ToSlash(directory) {
		return TerraformModuleFacts{}
	}

	facts := TerraformModuleFacts{Variables: module.variables}
	m := &migrator{directory: root}
	m.consumed = map[string]bool{}

	if backend := m.backend(module, settings); backend != nil {
		facts.Backend = map[string]string{}

		for _, name := range slices.Sorted(maps.Keys(backend)) {
			facts.Backend[name] = fmt.Sprint(backend[name])
		}
	}

	return facts
}

// ImageTagVariables are the input variables of Terraform modules that
// the Bash version set to the image tag of a deployment.
func ImageTagVariables() []string { return slices.Clone(imageTagVariables) }

// CredentialName tells whether the name of a setting looks like that of
// a credential, whose value a report does not print.
func CredentialName(name string) bool {
	return credentialName(strings.ToLower(name)) || credentialSetting(name)
}

// BashSettings returns the settings that the Bash version had for an
// environment while a command ran: those of taito-config.sh, with
// taito_env and taito_target_env, which the launcher set to the
// environment unless taito-config.sh set them, and taito_branch, which it
// derived from taito_env (see BashBranch).
func BashSettings(environment string, variables map[string]string) map[string]string {
	settings := maps.Clone(variables)

	if settings == nil {
		settings = map[string]string{}
	}

	for _, name := range []string{"taito_env", "taito_target_env"} {
		if settings[name] == "" {
			settings[name] = environment
		}
	}

	// The runtime of the Bash version set taito_branch from taito_env.
	if _, set := settings["taito_branch"]; !set {
		settings["taito_branch"] = BashBranch(settings["taito_env"])
	}

	return settings
}

// SecretValue tells whether a value looks like a credential, which a
// report does not print.
func SecretValue(value string) bool { return secretValue(value) }
