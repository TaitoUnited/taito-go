package project

import (
	"cmp"
	"fmt"
	"maps"
	"net"
	"path/filepath"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// MarkShared sets Inherited and SharedWith of the secrets and databases of
// config, the resolved configuration of one environment of file: whether
// the environment takes each from the base settings, and which other
// environments of the file have the same secret in the same store, or
// reach the same database. A pattern, such as pr-*, counts as one of them,
// by its name, when a name that it matches shares the secret or the
// database, such as a pattern that extends dev and keeps the secrets of
// dev. Local uses them to refuse a remote secret or database that it
// inherits from a base which another environment shares, such as the base
// of a migrated project, whose settings are those of dev; `environment
// destroy --secrets` and `secret generate --all --replace` to keep the
// secrets of other environments. An environment that does not resolve is
// left out.
func (file File) MarkShared(config *Effective) {
	if len(config.Secrets) == 0 && len(config.Databases) == 0 {
		return
	}

	overlay := file.environments[config.Environment]
	secrets := map[string][]string{}
	databases := map[string][]string{}

	samples := file.Samples(config.Environment)

	// Local is an environment without an entry too: then it is the base.
	if !slices.Contains(file.Environments(), LocalEnvironment) {
		samples = append(samples, Sample{Name: LocalEnvironment, Entry: LocalEnvironment})
	}

	slices.SortStableFunc(samples, func(a, b Sample) int {
		return cmp.Or(
			cmp.Compare(
				boolOrder(IsEnvironmentPattern(a.Entry)),
				boolOrder(IsEnvironmentPattern(b.Entry)),
			),
			cmp.Compare(a.Entry, b.Entry),
		)
	})

	for _, sample := range samples {
		if sample.Name == config.Environment {
			continue
		}

		other, err := file.Resolve(sample.Name)

		if err != nil {
			continue
		}

		// By location, whatever the other environment calls it: two
		// names of one secret or database are one secret or database.
		theirSecrets := map[string]bool{}

		for alias, theirs := range other.Secrets {
			theirSecrets[secretLocation(other, alias, theirs)] = true
		}

		for alias, ref := range config.Secrets {
			if location := secretLocation(*config, alias, ref); location != "" &&
				theirSecrets[location] {
				secrets[alias] = append(secrets[alias], sample.Entry)
			}
		}

		theirDatabases := map[string]bool{}

		for _, theirs := range other.Databases {
			theirDatabases[databaseLocation(other, theirs)] = true
		}

		for alias, db := range config.Databases {
			if theirDatabases[databaseLocation(*config, db)] {
				databases[alias] = append(databases[alias], sample.Entry)
			}
		}
	}

	// Copies, as config may share its maps with another resolution.
	config.Secrets = maps.Clone(config.Secrets)
	config.Databases = maps.Clone(config.Databases)

	for alias, ref := range config.Secrets {
		key, complete := walk(overlay, []string{"secrets", alias})
		ref.Inherited = (!complete || key == nil) && !setsSecretDefaults(overlay, ref)
		ref.SharedWith = strings.Join(secrets[alias], ", ")
		config.Secrets[alias] = ref
	}

	for alias, db := range config.Databases {
		db.Inherited = !setsDatabaseLocation(overlay, alias)
		db.SharedWith = strings.Join(databases[alias], ", ")
		config.Databases[alias] = db
	}
}

// setsDatabaseLocation tells whether overlay, the overrides of an
// environment, sets where the database with the alias is: its host, port,
// name, dialect or proxy. An override of another setting, such as the
// user, leaves the environment on the database of the base.
func setsDatabaseLocation(overlay *yaml.Node, alias string) bool {
	for _, field := range []string{"host", "port", "name", "dialect", "proxy"} {
		if key, complete := walk(overlay, []string{"databases", alias, field}); complete &&
			key != nil {
			return true
		}
	}

	return false
}

// setsSecretDefaults tells whether overlay, the overrides of an
// environment, sets a setting of secretDefaults that ref took, such as
// secretDefaults.store or secretDefaults.google.project: then the
// environment sets where the secret is itself.
func setsSecretDefaults(overlay *yaml.Node, ref Secret) bool {
	for _, taken := range ref.FromDefaults {
		path := append([]string{"secretDefaults"}, strings.Split(taken, ".")...)

		if key, complete := walk(overlay, path); complete && key != nil {
			return true
		}
	}

	return false
}

// secretLocation identifies where the value of the secret alias, ref, is
// in the environment of config: the same location in two environments is
// the same value. It is what the store is asked for, not how taito.yaml
// spells it: a file path is cleaned as the file store cleans it, and a
// plugin secret without a name has the name of its alias.
func secretLocation(config Effective, alias string, ref Secret) string {
	switch {
	case ref.Google != nil:
		return "google " + ref.Google.Project + " " + ref.Google.Name
	case ref.Kubernetes != nil:
		scope := ""

		if config.Kubernetes != nil {
			scope = config.Kubernetes.Context + " " + config.Kubernetes.Namespace
		}

		return "kubernetes " + scope + " " + ref.Kubernetes.Name + " " + ref.Kubernetes.Key
	case ref.AWS != nil:
		return fmt.Sprintf(
			"aws %s %s %t %s",
			ref.AWS.Region,
			ref.AWS.Profile,
			ref.AWS.ParameterStore,
			ref.AWS.Name,
		)
	case ref.File != nil:
		return "file " + filepath.Clean(filepath.FromSlash(ref.File.Path))
	case ref.Plugin != nil:
		return "plugin " + ref.Plugin.Store + " " + ref.Plugin.Location + " " +
			ref.Plugin.StoreName(alias)
	}

	return ""
}

// databaseLocation identifies the database that db reaches in the
// environment of config.
func databaseLocation(config Effective, db Database) string {
	location := fmt.Sprintf("%s %s %d %s", db.Dialect, hostIdentity(db.Host), db.TCPPort(), db.Name)

	switch proxy := db.Proxy; {
	case proxy == nil:
	case proxy.CloudSQL != nil:
		location += " cloudsql " + proxy.CloudSQL.Project + " " + proxy.CloudSQL.Region + " " + proxy.CloudSQL.Instance
	case proxy.Kubernetes != nil && config.Kubernetes != nil:
		location += fmt.Sprintf(
			" kubernetes %s %s %s %d",
			config.Kubernetes.Context,
			config.Kubernetes.Namespace,
			proxy.Kubernetes.Target,
			proxy.Kubernetes.Port,
		)
	case proxy.SSH != nil:
		location += " ssh " + proxy.SSH.Server
	case proxy.Local != nil:
		location += fmt.Sprintf(" local %d", proxy.Local.Port)
	}

	return location
}

// hostIdentity is host as one spelling of the server that it names: a
// DNS name in lower case without the dot of its root, and an IP address
// in its shortest form.
func hostIdentity(host string) string {
	host = strings.TrimSpace(host)

	if ip := net.ParseIP(strings.Trim(host, "[]")); ip != nil {
		return ip.String()
	}

	return strings.TrimSuffix(strings.ToLower(host), ".")
}

// boolOrder sorts false before true.
func boolOrder(value bool) int {
	if value {
		return 1
	}

	return 0
}
