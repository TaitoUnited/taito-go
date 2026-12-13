package project

import (
	"cmp"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
)

// legacySecret is an entry of taito_secrets: its name, such as
// orders-dev-session.secret, its method and its namespace.
type legacySecret struct {
	name, method, namespace string
}

// legacySecrets parses the taito_secrets of an environment, with
// taito_local_secrets in local and taito_remote_secrets elsewhere, which
// the runtime of 1.x adds, as the compatibility runtime does: an entry is
// NAME:METHOD or METHOD:NAME, the shorter part being the method, and the
// name may end in /NAMESPACE.
func legacySecrets(environment string, settings map[string]string) []legacySecret {
	extra := "taito_remote_secrets"

	if environment == LocalEnvironment {
		extra = "taito_local_secrets"
	}

	var secrets []legacySecret

	for _, entry := range strings.Fields(settings["taito_secrets"] + " " + settings[extra]) {
		name, method := entry, entry

		if index := strings.LastIndex(entry, ":"); index >= 0 {
			name, method = entry[:index], entry[index+1:]

			if len(method) > len(name) {
				name, method = method, name
			}
		}

		namespace := settings["taito_namespace"]

		if index := strings.LastIndex(name, "/"); index >= 0 {
			name, namespace = name[:index], name[index+1:]
		}

		secrets = append(secrets, legacySecret{name: name, method: method, namespace: namespace})
	}

	return secrets
}

// split splits the name of a secret like the stores of 1.x: underscores
// read as dashes, and the first dot separates the group from the property;
// a name without a dot is both.
func (secret legacySecret) split() (group, property string, ok bool) {
	group, property, split := strings.Cut(strings.ReplaceAll(secret.name, "_", "-"), ".")

	if !split {
		property = group
	}

	return group, property, group != "" && property != ""
}

// alias is the name of the secret in taito.yaml: its name in 1.x without
// the PROJECT-ENV- prefix that the names of most secrets have, so that an
// environment names its own secret alike, such as session.secret for
// orders-dev-session.secret and orders-local-session.secret.
func (secret legacySecret) alias(project, environment string) string {
	group, property, _ := secret.split()

	if trimmed := strings.TrimPrefix(group, project+"-"+environment+"-"); project != "" && trimmed != "" {
		group = trimmed
	}

	if !strings.Contains(secret.name, ".") {
		return group
	}

	return group + "." + property
}

// secretMapping is the secrets section of an environment, by alias, and
// the aliases of the 1.x names, which the database roles look up.
type secretMapping struct {
	sections map[string]any
	aliases  map[string]string
}

// secrets converts taito_secrets to the secrets section, where the store
// that 1.x uses for the environment is unambiguous: the files of the
// docker-compose plugin in local, and Google Secret Manager with the
// gcp-secrets plugin, when it is not a backup and no kubectl plugin keeps
// the secrets too. taito_secrets stays in legacy.variables, as the 1.x
// commands read it.
func (m *migrator) secrets(environment string, settings map[string]string, plugins []any) secretMapping {
	mapping := secretMapping{sections: map[string]any{}, aliases: map[string]string{}}
	secrets := legacySecrets(environment, settings)

	if len(secrets) == 0 {
		return mapping
	}

	project := settings["taito_project"]
	location := settings["taito_provider_secrets_location"]
	google := pluginEnabled(plugins, "gcp-secrets", environment) && !pluginEnabled(plugins, "kubectl", environment) &&
		ValidName(location) && settings["taito_provider_secrets_mode"] != "backup"
	files := environment == LocalEnvironment && pluginEnabled(plugins, "docker-compose", environment)

	var unmapped []string

	for _, secret := range secrets {
		group, property, ok := secret.split()
		// An environment that 1.x runs as another, such as pr-123 as dev,
		// names its secrets after that one.
		alias := secret.alias(project, cmp.Or(settings["taito_env"], environment))
		id := secret.namespace + "_" + group + "_" + property

		switch {
		case !ok || !ValidName(alias) || !ValidName(group) || !ValidName(property):
			unmapped = append(unmapped, secret.name)
		case mapping.aliases[secret.name] != "" || mapping.sections[alias] != nil:
			// A secret listed twice keeps its first entry.
		case files:
			mapping.sections[alias] = section{"file": map[string]any{"path": path.Join("secrets", environment, group+"."+property)}}
		case google && ValidName(secret.namespace) && ValidName(id):
			mapping.sections[alias] = section{"google": map[string]any{"project": location, "name": id}}
		default:
			unmapped = append(unmapped, secret.name)
		}

		if mapping.sections[alias] != nil && mapping.aliases[secret.name] == "" {
			mapping.aliases[secret.name] = alias
		}
	}

	switch {
	case files && len(mapping.sections) > 0:
		m.note(NoteMapped, "secrets", "from taito_secrets: files under secrets/"+environment+
			", where the docker-compose plugin of 1.x keeps them, so that both versions read the same files", environment)
	case len(mapping.sections) > 0:
		m.note(NoteMapped, "secrets", "from taito_secrets and taito_provider_secrets_location: Google Secret Manager, "+
			"as the gcp-secrets plugin names the secrets", environment)
	}

	if len(unmapped) > 0 {
		m.unmappedSecrets = true
		m.note(NoteReview, "secrets", fmt.Sprintf("taito_secrets lists %s, whose store the migration cannot tell (only the "+
			"files of the docker-compose plugin in local and the gcp-secrets plugin without kubectl are mapped); "+
			"add them under secrets by hand", strings.Join(unmapped, ", ")), environment)
	}

	return mapping
}

// passwordSecrets sets the passwordSecret of each database to the secret
// of its connection user, when 1.x reads the password of that role from a
// secret that the environment maps: db_ALIAS_ROLE_secret, by default
// NAME-db-app.password and NAME-db-mgr.password. The roles themselves get
// none, as a password setting there makes Taito create the users.
func (m *migrator) passwordSecrets(environment string, databases map[string]Database, settings map[string]string, mapping secretMapping) {
	for _, alias := range slices.Sorted(maps.Keys(databases)) {
		db := databases[alias]
		name := strings.ReplaceAll(db.Name, "_", "-")
		user := db.ConnectionUser()

		for _, role := range []struct {
			user, secret string
		}{
			{db.Roles.App.User, cmp.Or(settings["db_"+alias+"_app_secret"], name+"-db-app.password")},
			{db.Roles.Manager.User, cmp.Or(settings["db_"+alias+"_mgr_secret"], name+"-db-mgr.password")},
			{db.Roles.Viewer.User, settings["db_"+alias+"_viewer_secret"]},
			{db.Roles.Default.User, settings["db_"+alias+"_default_secret"]},
		} {
			secret := mapping.aliases[role.secret]

			if role.user == "" || role.user != user || secret == "" || db.PasswordEnv != "" {
				continue
			}

			db.PasswordSecret = secret
			databases[alias] = db

			m.note(NoteMapped, "databases."+alias+".passwordSecret", fmt.Sprintf("secret %s, which holds the password of %s, "+
				"the user that the Go database commands connect as", secret, user), environment)

			break
		}
	}
}
