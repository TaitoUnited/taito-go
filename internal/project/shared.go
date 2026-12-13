package project

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// MarkShared sets Inherited and SharedWith of the secrets and databases of
// config, the resolved configuration of one environment of file: whether
// the environment takes each from the base settings, and which other
// environments of the file have the same secret in the same store, or
// reach the same database. Local uses them to refuse a remote secret or
// database that it inherits from a base which another environment shares,
// such as the base of a migrated project, whose settings are those of dev;
// `environment destroy --secrets` to keep the secrets of other
// environments. An environment that does not resolve is left out.
func (file File) MarkShared(config *Effective) {
	if len(config.Secrets) == 0 && len(config.Databases) == 0 {
		return
	}

	overlay := file.environments[config.Environment]
	secrets := map[string][]string{}
	databases := map[string][]string{}

	names := slices.Collect(maps.Keys(file.environments))

	// Local is an environment without an entry too: then it is the base.
	if !slices.Contains(names, LocalEnvironment) {
		names = append(names, LocalEnvironment)
	}

	slices.Sort(names)

	for _, name := range names {
		if name == config.Environment {
			continue
		}

		other, err := file.Resolve(name)

		if err != nil {
			continue
		}

		for alias, ref := range config.Secrets {
			if theirs, found := other.Secrets[alias]; found && secretLocation(*config, ref) == secretLocation(other, theirs) {
				secrets[alias] = append(secrets[alias], name)
			}
		}

		for alias, db := range config.Databases {
			if theirs, found := other.Databases[alias]; found && databaseLocation(*config, db) == databaseLocation(other, theirs) {
				databases[alias] = append(databases[alias], name)
			}
		}
	}

	// Copies, as config may share its maps with another resolution.
	config.Secrets = maps.Clone(config.Secrets)
	config.Databases = maps.Clone(config.Databases)

	for alias, ref := range config.Secrets {
		key, complete := walk(overlay, []string{"secrets", alias})
		ref.Inherited = !complete || key == nil
		ref.SharedWith = strings.Join(secrets[alias], ", ")
		config.Secrets[alias] = ref
	}

	for alias, db := range config.Databases {
		key, complete := walk(overlay, []string{"databases", alias})
		db.Inherited = !complete || key == nil
		db.SharedWith = strings.Join(databases[alias], ", ")
		config.Databases[alias] = db
	}
}

// secretLocation identifies where the value of ref is in the environment
// of config: the same location in two environments is the same value.
func secretLocation(config Effective, ref Secret) string {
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
		return fmt.Sprintf("aws %s %s %t %s", ref.AWS.Region, ref.AWS.Profile, ref.AWS.ParameterStore, ref.AWS.Name)
	case ref.File != nil:
		return "file " + ref.File.Path
	}

	return ""
}

// databaseLocation identifies the database that db reaches in the
// environment of config.
func databaseLocation(config Effective, db Database) string {
	location := fmt.Sprintf("%s %s %d %s", db.Dialect, db.Host, db.TCPPort(), db.Name)

	switch proxy := db.Proxy; {
	case proxy == nil:
	case proxy.CloudSQL != nil:
		location += " cloudsql " + proxy.CloudSQL.Project + " " + proxy.CloudSQL.Region + " " + proxy.CloudSQL.Instance
	case proxy.Kubernetes != nil && config.Kubernetes != nil:
		location += fmt.Sprintf(" kubernetes %s %s %s %d", config.Kubernetes.Context, config.Kubernetes.Namespace, proxy.Kubernetes.Target, proxy.Kubernetes.Port)
	case proxy.SSH != nil:
		location += " ssh " + proxy.SSH.Server
	case proxy.Local != nil:
		location += fmt.Sprintf(" local %d", proxy.Local.Port)
	}

	return location
}
