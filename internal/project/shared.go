package project

import (
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"path/filepath"
	"regexp"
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
	shared := sharing{
		file:      file,
		config:    *config,
		secrets:   map[string][]string{},
		databases: map[string][]string{},
		users:     map[string][]string{},
		resolved:  map[string]*locations{},
	}

	names := slices.Clone(file.Environments())

	// Local is an environment without an entry too: then it is the base.
	if !slices.Contains(names, LocalEnvironment) {
		names = append(names, LocalEnvironment)
	}

	slices.Sort(names)

	for _, name := range names {
		if name == config.Environment {
			continue
		}

		if theirs := shared.locate(name); theirs != nil {
			shared.add(name, func(location string) bool { return theirs.has(location) })
		}
	}

	for _, pattern := range file.Patterns() {
		shared.addPattern(pattern)
	}

	// Copies, as config may share its maps with another resolution.
	config.Secrets = maps.Clone(config.Secrets)
	config.Databases = maps.Clone(config.Databases)

	for alias, ref := range config.Secrets {
		key, complete := walk(overlay, []string{"secrets", alias})
		ref.Inherited = (!complete || key == nil) && !setsSecretDefaults(overlay, ref)
		ref.SharedWith = strings.Join(shared.secrets[alias], ", ")
		config.Secrets[alias] = ref
	}

	for alias, db := range config.Databases {
		db.Inherited = !setsDatabaseLocation(overlay, alias)
		db.SharedWith = strings.Join(shared.databases[alias], ", ")
		db.UsersSharedWith = strings.Join(shared.users[alias], ", ")
		config.Databases[alias] = db
	}
}

// locations are the secrets, the databases and the database users of one
// environment, each as a string that is the same in two environments when
// they reach the same thing.
type locations map[string]bool

func (set locations) has(location string) bool { return location != "" && set[location] }

func locate(config Effective) locations {
	set := locations{}

	for alias, ref := range config.Secrets {
		set[secretLocation(config, alias, ref)] = true
	}

	for _, db := range config.Databases {
		set[databaseLocation(config, db)] = true

		for _, user := range databaseUsers(db) {
			set[userLocation(config, db, user)] = true
		}
	}

	return set
}

// sharing collects, for the secrets and databases of config, the other
// environments of file that reach them too.
type sharing struct {
	file      File
	config    Effective
	secrets   map[string][]string
	databases map[string][]string
	users     map[string][]string
	resolved  map[string]*locations
}

// locate returns the locations of the environment name, or nil when it
// does not resolve.
func (shared *sharing) locate(name string) locations {
	if set, found := shared.resolved[name]; found {
		if set == nil {
			return nil
		}

		return *set
	}

	other, err := shared.file.Resolve(name)

	if err != nil {
		shared.resolved[name] = nil

		return nil
	}

	set := locate(other)
	shared.resolved[name] = &set

	return set
}

// add records entry for each secret, database and database user of the
// environment that theirs reports as one of another environment.
func (shared *sharing) add(entry string, theirs func(location string) bool) {
	record := func(list map[string][]string, alias string) {
		if !slices.Contains(list[alias], entry) {
			list[alias] = append(list[alias], entry)
		}
	}

	for alias, ref := range shared.config.Secrets {
		if theirs(secretLocation(shared.config, alias, ref)) {
			record(shared.secrets, alias)
		}
	}

	for alias, db := range shared.config.Databases {
		if theirs(databaseLocation(shared.config, db)) {
			record(shared.databases, alias)
		}

		for _, user := range databaseUsers(db) {
			if theirs(userLocation(shared.config, db, user)) {
				record(shared.users, alias)

				break
			}
		}
	}
}

// sharedSampleSuffix is the suffix of the name that stands for the environments
// of a pattern: where it shows in a location, the location is one for
// each environment of the pattern.
const sharedSampleSuffix = "90817263"

// addPattern records what the environments of pattern, such as pr-*,
// share with the environment. A location that is the same for every
// environment of the pattern, such as the database of dev that the pattern
// inherits, is recorded under the pattern. One that has the name in it,
// such as a database shop_${env.suffix}, is the template of a location:
// when a location of the environment fits it, as shop_42 does, the
// environment of the pattern that the location belongs to, pr-42, is
// resolved and compared, and recorded by its name. A sample name would
// not find it: pr-1 has shop_1.
func (shared *sharing) addPattern(pattern string) {
	prefix := strings.TrimSuffix(pattern, "*")
	sample := prefix + sharedSampleSuffix

	if sample == shared.config.Environment || shared.file.PatternOf(sample) != pattern {
		return
	}

	theirs := shared.locate(sample)

	if theirs == nil {
		return
	}

	var templates []*regexp.Regexp

	for location := range theirs {
		if parts := strings.Split(location, sharedSampleSuffix); len(parts) > 1 {
			for index, part := range parts {
				parts[index] = regexp.QuoteMeta(part)
			}

			templates = append(
				templates,
				regexp.MustCompile("^"+strings.Join(parts, "(.+?)")+"$"),
			)
		}
	}

	// The same for every environment of the pattern.
	fixed := func(location string) bool {
		return theirs.has(location) && !strings.Contains(location, sharedSampleSuffix)
	}

	shared.add(pattern, fixed)

	// The names of the pattern that the locations of the environment
	// would belong to. An environment of the pattern itself has locations
	// that fit its own templates: those are its own.
	names := map[string]bool{}

	shared.add("", func(location string) bool {
		for _, template := range templates {
			if match := template.FindStringSubmatch(location); match != nil {
				names[prefix+match[1]] = true
			}
		}

		return false
	})

	for _, name := range slices.Sorted(maps.Keys(names)) {
		if name == shared.config.Environment || shared.file.PatternOf(name) != pattern {
			continue
		}

		if theirs := shared.locate(name); theirs != nil {
			shared.add(name, func(location string) bool {
				return theirs.has(location) && !fixed(location)
			})
		}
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
		return "file " + fileLocation(config.Directory, ref.File.Path)
	case ref.Plugin != nil:
		return "plugin " + ref.Plugin.Store + " " + ref.Plugin.Location + " " +
			ref.Plugin.StoreName(alias)
	}

	return ""
}

// SameSecret tells whether the secret alias is one value in one store in
// the environments of a and b, so that a copy between them changes
// nothing.
func SameSecret(a, b Effective, alias string) bool {
	first, declared := a.Secrets[alias]
	second, also := b.Secrets[alias]

	if !declared || !also {
		return false
	}

	location := secretLocation(a, alias, first)

	return location != "" && location == secretLocation(b, alias, second)
}

// fileLocation identifies the file at path, relative to the project
// directory, with its symbolic links followed as far as it exists: two
// paths through a linked directory are one file. A path that cannot be
// read stays as it is written.
func fileLocation(directory, path string) string {
	cleaned := filepath.Clean(filepath.FromSlash(path))

	if directory == "" {
		return cleaned
	}

	resolved, err := ResolveExisting(filepath.Join(directory, cleaned))

	if err != nil {
		return cleaned
	}

	if root, err := filepath.EvalSymlinks(directory); err == nil {
		if relative, err := filepath.Rel(root, resolved); err == nil {
			return relative
		}
	}

	return resolved
}

// ResolveExisting follows the symbolic links of the longest part of path
// that exists, and keeps the rest as it is.
func ResolveExisting(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)

	switch {
	case err == nil:
		return resolved, nil
	case !errors.Is(err, os.ErrNotExist):
		return "", err
	}

	parent := filepath.Dir(path)

	if parent == path {
		return path, nil
	}

	resolved, err = ResolveExisting(parent)

	return filepath.Join(resolved, filepath.Base(path)), err
}

// databaseLocation identifies the database that db reaches in the
// environment of config: its server and its name.
func databaseLocation(config Effective, db Database) string {
	return "database " + databaseServer(config, db) + " " + db.Name
}

// userLocation identifies a user of the server of db.
func userLocation(config Effective, db Database, user string) string {
	return "user " + databaseServer(config, db) + " " + user
}

// databaseUsers lists the names of the users that the settings of db
// name: the user of the commands and those of the roles.
func databaseUsers(db Database) []string {
	var users []string

	for _, user := range []string{
		db.User,
		db.Roles.App.User,
		db.Roles.Manager.User,
		db.Roles.Viewer.User,
		db.Roles.Default.User,
	} {
		if user != "" && !slices.Contains(users, user) {
			users = append(users, user)
		}
	}

	return users
}

// databaseServer identifies the database server that db is on in the
// environment of config, by its far end. Behind a Cloud SQL or Kubernetes
// proxy that is the instance or the pod: host and port are the local end
// of the proxy there, which two environments may set differently for one
// server. Behind an SSH proxy it is the address as the SSH server sees it.
func databaseServer(config Effective, db Database) string {
	address := fmt.Sprintf("%s %s %d", db.Dialect, hostIdentity(db.Host), db.TCPPort())

	switch proxy := db.Proxy; {
	case proxy == nil:
	case proxy.CloudSQL != nil:
		return db.Dialect + " cloudsql " + proxy.CloudSQL.Project + " " +
			proxy.CloudSQL.Region + " " + proxy.CloudSQL.Instance
	case proxy.Kubernetes != nil && config.Kubernetes != nil:
		return fmt.Sprintf(
			"%s kubernetes %s %s %s %d",
			db.Dialect,
			config.Kubernetes.Context,
			config.Kubernetes.Namespace,
			proxy.Kubernetes.Target,
			proxy.Kubernetes.Port,
		)
	case proxy.SSH != nil:
		return address + " ssh " + proxy.SSH.Server
	case proxy.Local != nil:
		return address + fmt.Sprintf(" local %d", proxy.Local.Port)
	}

	return address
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
