package project

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"net"
	"regexp"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/database"
	"github.com/TaitoUnited/taito-go/internal/workload"
)

// Database is a database target: how the database commands and the legacy
// database plugins reach one database.
type Database struct {
	// Dialect is the database engine.
	Dialect string `yaml:"dialect" schema:"required,enum=postgres|mysql"`
	// Host is the address that clients connect to. With a `cloudSQL` or
	// `kubernetes` proxy it is the local end of the proxy, such as
	// `127.0.0.1`. With a `local` proxy it is the address inside the network
	// of the database, such as a Docker Compose service name; the database
	// commands connect to `127.0.0.1` and the published port instead. With an `ssh` proxy it is
	// the address of the database as the SSH server sees it, such as
	// `127.0.0.1` for a database on the server itself; the database
	// commands connect to the local end of the tunnel.
	Host string `yaml:"host" schema:"required"`
	// Port is the TCP port of `host`. 0 is the same as leaving it out.
	// With a `local` or `ssh` proxy the Go database commands connect to the
	// port of the proxy.
	Port int `yaml:"port,omitempty" schema:"min=0,max=65535" default:"5432 for postgres, 3306 for mysql"`
	// Name is the name of the database on the server.
	Name string `yaml:"name" schema:"required"`
	// User is the user of database connections. When `roles.manager` has
	// `passwordEnv` or `passwordSecret`, `taito-go database create`, `drop`,
	// `recreate` and `kill` connect as the manager for PostgreSQL, and as
	// `masterUser`, when set, for MySQL instead. Without `user` the commands
	// connect as the default user, then the manager, except that `create`, `drop`,
	// `recreate` and `kill` connect to PostgreSQL as the manager outside
	// `local`.
	User string `yaml:"user,omitempty" schema:"pattern=noSpace" default:"roles.default.user, then roles.manager.user, then name"`
	// PasswordEnv names the environment variable that holds the password of
	// `user`, or without `user` of the user that the commands connect as by
	// default. The database commands fail when it is not set. A command that
	// connects as another user, such as `taito-go database create` as the
	// manager, uses the password setting of that user's role in `roles`, or
	// without one leaves the password out, and the client asks for it.
	PasswordEnv string `yaml:"passwordEnv,omitempty" schema:"pattern=variable"`
	// PasswordSecret names a secret of `secrets` that holds the password of
	// `user`; the database commands read it from its store. It cannot be
	// combined with `passwordEnv`.
	PasswordSecret string `yaml:"passwordSecret,omitempty"`
	// MigrationsDirectory is the Sqitch project of the `taito-go database
	// migrate` commands, relative to the project root.
	MigrationsDirectory string `yaml:"migrationsDirectory,omitempty" schema:"pattern=relativePath"`
	// Migrate names the tasks that run the `taito-go database migrate`
	// commands with the migration tool of the project, such as Drizzle,
	// Prisma, Flyway or golang-migrate, by command: `deploy`, `revert`,
	// `status`, `verify`, `rebase`, `log` and `add`. A command with a task
	// runs it instead of Sqitch, with the connection settings of the
	// database in `TAITO_DATABASE_*` environment variables and the proxy
	// of the database running.
	Migrate map[string]string `yaml:"migrate,omitempty" schema:"keyenum=deploy|revert|status|verify|rebase|log|add"`
	// InitFile is an SQL file, relative to the project root, that
	// `taito-go database create` and `recreate` run in the new database,
	// such as one that creates extensions.
	InitFile string `yaml:"initFile,omitempty" schema:"pattern=relativePath"`
	// MaintenanceDatabase is the PostgreSQL database that `taito-go database
	// create`, `drop`, `recreate` and `kill` connect to, because a database
	// cannot be created or dropped while connected to it.
	MaintenanceDatabase string `yaml:"maintenanceDatabase,omitempty" default:"postgres"`
	// Locale is the locale of a PostgreSQL database that `taito-go database
	// create` and `recreate` create, such as `fi_FI.UTF-8`: its collation,
	// which sorts text, and its character classes, with the encoding UTF8.
	// The server must have the locale: `SELECT collname FROM pg_collation`
	// lists them. Without it the database gets the locale of the server. A
	// database keeps the locale it was created with, so the setting changes
	// nothing in one that exists.
	Locale string `yaml:"locale,omitempty" schema:"pattern=locale"`
	// PostgresTLS configures TLS for the PostgreSQL clients of the `taito-go
	// database` commands.
	PostgresTLS *PostgresTLS `yaml:"postgresTLS,omitempty"`
	// MySQLTLS configures TLS for the MySQL clients of the `taito-go database`
	// commands.
	MySQLTLS *DatabaseTLS `yaml:"mysqlTLS,omitempty"`
	// Proxy tells how to reach a database that clients cannot reach
	// directly. `taito-go database proxy` forwards it to a local port. The other
	// database commands connect to `host` and `port`, and start the proxy
	// for the time they run when `host` is this computer and the port is
	// closed. With a `local` or `ssh` proxy they connect to `127.0.0.1` and
	// the port of the proxy, and start an `ssh` proxy when that port is
	// closed.
	Proxy *DatabaseProxy `yaml:"proxy,omitempty"`

	// The settings of the legacy database plugins, which they read as
	// db_ALIAS_* settings.

	// Create tells `taito-go environment apply` to create the database when
	// it does not exist, and to create or update its managed users, before
	// the workflow runs; `taito-go environment destroy --databases` drops it.
	Create *bool `yaml:"create,omitempty"`
	// MasterUser is the administrator of the database server. `taito-go
	// database create` creates the users of `roles` as this user, and
	// otherwise as the user of the database commands.
	MasterUser string `yaml:"masterUser,omitempty" schema:"pattern=noSpace"`
	// MasterPasswordEnv names the environment variable that holds the
	// password of `masterUser`. Without it and `masterPasswordSecret`, the
	// database client asks for the password.
	MasterPasswordEnv string `yaml:"masterPasswordEnv,omitempty" schema:"pattern=variable"`
	// MasterPasswordSecret names a secret of `secrets` that holds the
	// password of `masterUser`. It cannot be combined with
	// `masterPasswordEnv`.
	MasterPasswordSecret string `yaml:"masterPasswordSecret,omitempty"`
	// Roles are the users of the database. `taito-go database create`,
	// `recreate` and `users` grant the manager, the app and the viewer that
	// name a user the privileges of their role, and skip one that is not on
	// the server with a note. `create` and `users` also create the users that
	// have a password setting, when the manager has one.
	Roles DatabaseRoles `yaml:"roles,omitempty"`

	// Inherited tells that the environment takes the database from the
	// base settings, and SharedWith names the other environments,
	// comma-separated, that reach the same database; see Secret.
	Inherited  bool   `yaml:"-" json:"-"`
	SharedWith string `yaml:"-" json:"-"`
	// UsersSharedWith names the other environments, comma-separated, whose
	// settings name a user of this database on the same server, such as a
	// pull request environment that has a database of its own and the
	// users of dev.
	UsersSharedWith string `yaml:"-" json:"-"`
}

// DatabaseRoles are the users of a database, by the role each has.
type DatabaseRoles struct {
	// App is the user of the application: it reads and writes data.
	App DatabaseRole `yaml:"app,omitempty"`
	// Manager owns the database and its schema, and runs migrations.
	// `taito-go database create`, `drop`, `recreate` and `kill` connect to a
	// PostgreSQL database as the manager. When `passwordEnv` or
	// `passwordSecret` is set, `create` also creates the manager and the
	// other users with a password setting, and the manager takes precedence
	// over `user`. Without either, `user` takes precedence, and the
	// commands connect as the manager with the password of
	// `connectPasswordEnv` or `connectPasswordSecret`, or the client asks
	// for it. In `local`, a manager without any password setting gives way
	// to the user of the other commands, with its password, as a local
	// database usually has only the user it was created with.
	Manager DatabaseRole `yaml:"manager,omitempty"`
	// Viewer has read-only access.
	Viewer DatabaseRole `yaml:"viewer,omitempty"`
	// Default is the user of connections that name no other user.
	Default DatabaseRole `yaml:"default,omitempty"`
}

// DatabaseRole is a database user.
type DatabaseRole struct {
	// User is the name of the user.
	User string `yaml:"user,omitempty" schema:"pattern=noSpace"`
	// PasswordEnv names the environment variable that holds the password
	// that `taito-go database create` gives the user.
	PasswordEnv string `yaml:"passwordEnv,omitempty" schema:"pattern=variable"`
	// PasswordSecret names a secret of `secrets` that holds the password
	// that `taito-go database create` gives the user. It cannot be combined
	// with `passwordEnv`.
	PasswordSecret string `yaml:"passwordSecret,omitempty"`
	// ConnectPasswordEnv names the environment variable that holds the
	// password of a user that exists already and that Taito does not
	// create, such as a manager that an administrator created. The database
	// commands connect as the user with it, and `taito-go database connect
	// --user` too; `taito-go database create` grants the user the privileges
	// of its role, and leaves its password alone. It cannot be combined with
	// `passwordEnv` or `passwordSecret`.
	ConnectPasswordEnv string `yaml:"connectPasswordEnv,omitempty" schema:"pattern=variable"`
	// ConnectPasswordSecret names a secret of `secrets` that holds the
	// password of a user that exists already, like `connectPasswordEnv`. It
	// cannot be combined with `connectPasswordEnv`, `passwordEnv` or
	// `passwordSecret`.
	ConnectPasswordSecret string `yaml:"connectPasswordSecret,omitempty"`
}

// Managed tells whether Taito creates the user: it has a password setting.
func (role DatabaseRole) Managed() bool {
	return role.PasswordEnv != "" || role.PasswordSecret != ""
}

// Password returns the settings that hold the password of the user, the
// variable and the secret, of which at most one is set: those of the
// password that taito gives it, or of the password of a user that exists
// already.
func (role DatabaseRole) Password() (env, secret string) {
	if role.Managed() {
		return role.PasswordEnv, role.PasswordSecret
	}

	return role.ConnectPasswordEnv, role.ConnectPasswordSecret
}

// HasPassword tells whether the configuration holds the password of the
// user.
func (role DatabaseRole) HasPassword() bool {
	env, secret := role.Password()

	return env != "" || secret != ""
}

// Role returns the role of db whose user is user, and whether it has one.
func (db Database) Role(user string) (DatabaseRole, bool) {
	for _, role := range []DatabaseRole{db.Roles.Manager, db.Roles.App, db.Roles.Viewer, db.Roles.Default} {
		if user != "" && role.User == user {
			return role, true
		}
	}

	return DatabaseRole{}, false
}

// ConnectionUser is the user of the Go commands: user, or like the legacy
// plugins the default user, then the manager, whose name defaults to that
// of the database.
func (db Database) ConnectionUser() string {
	return cmp.Or(db.User, db.Roles.Default.User, db.Roles.Manager.User, db.Name)
}

// LifecycleUser is the user that `taito-go database create`, `drop`,
// `recreate` and `kill` connect to a PostgreSQL database as in environment
// when the manager has no password setting: user, then the manager, then
// the user of the other commands. Like Taito CLI (Bash) they run as the
// manager, the owner of the database, rather than as the default user, who
// is often the application. An explicit user still comes first: it is the
// user of every connection, whose password `passwordEnv` and
// `passwordSecret` hold. A manager with a password setting is the one Taito
// creates, and replaces user for these commands; see DatabaseRoles.Manager.
//
// In local, a manager without a password setting, or a connectPasswordEnv
// or connectPasswordSecret, gives way to the user of the other commands,
// with its password: a local database, such as the one
// that Docker Compose creates with POSTGRES_USER, usually has only that
// user, and local has no password of the manager. Taito CLI (Bash) connected
// as the manager there too, with an empty password.
func (db Database) LifecycleUser(environment string) string {
	if environment == LocalEnvironment && !db.Roles.Manager.HasPassword() {
		return db.ConnectionUser()
	}

	return cmp.Or(db.User, db.Roles.Manager.User, db.ConnectionUser())
}

// LocalAddress is the loopback address of a database with a local proxy.
const LocalAddress = "127.0.0.1"

// ClientEndpoint is the address that the Go database commands connect to:
// host and the TCP port, or for a database with a local or SSH proxy, which
// the commands reach on this computer, the loopback address and the port of
// the proxy. Host stays the address of the database as its own network
// sees it: inside the network of a local database, for the Taito CLI (Bash)
// plugins, and on the SSH server for an SSH proxy.
func (db Database) ClientEndpoint() (string, int) {
	switch {
	case db.Proxy == nil:
	case db.Proxy.Local != nil:
		return LocalAddress, cmp.Or(db.Proxy.Local.Port, db.TCPPort())
	case db.Proxy.SSH != nil:
		return LocalAddress, cmp.Or(db.Proxy.SSH.Port, db.TCPPort())
	}

	return db.Host, db.TCPPort()
}

// DatabaseTLS holds the certificates of a TLS connection: files relative
// to the project root, or secrets of `secrets`, which the database
// commands write to files of their own while they run.
type DatabaseTLS struct {
	// CA is the certificate authority that signed the server certificate.
	CA string `yaml:"ca,omitempty" schema:"pattern=relativePath"`
	// Certificate is the client certificate. It needs `key` or
	// `keySecret`.
	Certificate string `yaml:"certificate,omitempty" schema:"pattern=relativePath"`
	// Key is the private key of the client certificate. It needs
	// `certificate` or `certificateSecret`.
	Key string `yaml:"key,omitempty" schema:"pattern=relativePath"`
	// CASecret names a secret of `secrets` that holds the certificate
	// authority, instead of `ca`. The database commands read it from its
	// store and write it to a file that only you can read, in a temporary
	// directory that they remove when they end.
	CASecret string `yaml:"caSecret,omitempty"`
	// CertificateSecret names a secret of `secrets` that holds the client
	// certificate, instead of `certificate`, as `caSecret` does.
	CertificateSecret string `yaml:"certificateSecret,omitempty"`
	// KeySecret names a secret of `secrets` that holds the private key of
	// the client certificate, instead of `key`, as `caSecret` does.
	KeySecret string `yaml:"keySecret,omitempty"`
}

// PostgresTLS configures TLS for the PostgreSQL clients.
type PostgresTLS struct {
	// Mode is the PostgreSQL sslmode, which Taito passes as PGSSLMODE.
	Mode        string `yaml:"mode,omitempty" schema:"required,enum=disable|allow|prefer|require|verify-ca|verify-full"`
	DatabaseTLS `yaml:",inline"`
}

// DatabaseProxy tells how to reach a database. Set exactly one of its
// providers.
type DatabaseProxy struct {
	// CloudSQL forwards a Google Cloud SQL instance with the Cloud SQL Auth
	// Proxy.
	CloudSQL *CloudSQLProxy `yaml:"cloudSQL,omitempty"`
	// Kubernetes forwards a port of a pod with kubectl port-forward.
	Kubernetes *KubernetesProxy `yaml:"kubernetes,omitempty"`
	// Local marks a database that this computer already publishes on a
	// local port, such as one that Docker Compose publishes. The Go database
	// commands connect to `127.0.0.1` and its port, and `taito-go database
	// proxy` prints that address.
	Local *LocalProxy `yaml:"local,omitempty"`
	// SSH forwards the database through an SSH server with an SSH tunnel,
	// `ssh -L`, from `127.0.0.1` and its port to `host` and `port` of the
	// database as the server sees them. ssh runs on this computer, with your
	// keys, agent and SSH config, also in container mode.
	SSH *SSHProxy `yaml:"ssh,omitempty"`
}

// SSHProxy forwards a database through an SSH server.
type SSHProxy struct {
	// Server is the SSH server, as `[USER@]HOST`: a host name, an address or
	// a `Host` of your SSH config, which also sets the SSH port, key and
	// jump hosts.
	Server string `yaml:"server,omitempty" schema:"required,pattern=sshDestination"`
	// Port is the local end of the tunnel on `127.0.0.1`, which the Go
	// database commands connect to. Pick a port that no local database
	// uses: the commands reuse whatever listens on it.
	Port int `yaml:"port,omitempty" schema:"min=0,max=65535" default:"the port of the database"`
}

// LocalProxy is a database that this computer publishes on a local port.
type LocalProxy struct {
	// Port is the published port on `127.0.0.1`.
	Port int `yaml:"port,omitempty" schema:"min=0,max=65535" default:"the port of the database"`
}

// Remote reports whether db is on another computer: the commands reach it
// through a Cloud SQL, Kubernetes or SSH proxy, or directly at an address
// that is not a loopback address, or at a host name with a domain, such as
// db.example.com. A name without a domain, such as the service name of a
// Docker Compose database, and the names under localhost and
// host.docker.internal count as local.
func (db Database) Remote() bool {
	if db.RemoteProxy() != "" {
		return true
	}

	if db.Proxy != nil && db.Proxy.Local != nil {
		return false
	}

	if ip := net.ParseIP(db.Host); ip != nil {
		return !ip.IsLoopback()
	}

	host := strings.TrimSuffix(strings.ToLower(db.Host), ".")

	return strings.Contains(host, ".") && !strings.HasSuffix(host, ".localhost") &&
		host != "host.docker.internal"
}

// RemoteProxy names the proxy of db that reaches a remote database, such
// as "a Cloud SQL proxy", or is empty without one.
func (db Database) RemoteProxy() string {
	switch {
	case db.Proxy == nil:
		return ""
	case db.Proxy.CloudSQL != nil:
		return "a Cloud SQL proxy"
	case db.Proxy.Kubernetes != nil:
		return "a Kubernetes proxy"
	case db.Proxy.SSH != nil:
		return "an SSH tunnel"
	}

	return ""
}

// CloudSQLProxy forwards a Google Cloud SQL instance.
type CloudSQLProxy struct {
	// Project is the Google Cloud project of the instance.
	Project string `yaml:"project,omitempty" schema:"required,pattern=name"`
	// Region is the region of the instance.
	Region string `yaml:"region,omitempty" schema:"required,pattern=name"`
	// Instance is the name of the Cloud SQL instance.
	Instance string `yaml:"instance,omitempty" schema:"required,pattern=name"`
	// CredentialsFile is a service account key file, relative to the
	// project root.
	CredentialsFile string `yaml:"credentialsFile,omitempty" schema:"pattern=relativePath" default:"the gcloud application default credentials"`
}

// KubernetesProxy forwards a port of a pod of a Kubernetes target.
type KubernetesProxy struct {
	// Target names a target of `kubernetes.targets` whose pod runs the
	// database.
	Target string `yaml:"target,omitempty" schema:"required,pattern=name"`
	// Port is the port of the database in the pod.
	Port int `yaml:"port,omitempty" schema:"required,min=1,max=65535"`
	// Namespace is the Kubernetes namespace of the pod, for a proxy that
	// another namespace than `kubernetes.namespace` runs, such as one that
	// several projects share. In it, the pod is found by the selector of
	// the target alone, without `kubernetes.selector`.
	Namespace string `yaml:"namespace,omitempty" schema:"pattern=dnsLabel,maxLength=63" default:"kubernetes.namespace"`
}

func (proxy *DatabaseProxy) validate(alias string) error {
	if proxy == nil {
		return nil
	}

	providers := 0

	for _, present := range []bool{proxy.CloudSQL != nil, proxy.Kubernetes != nil, proxy.Local != nil, proxy.SSH != nil} {
		if present {
			providers++
		}
	}

	if providers != 1 {
		return fmt.Errorf("databases entry %q needs exactly one proxy provider", alias)
	}

	if local := proxy.Local; local != nil && (local.Port < 0 || local.Port > workload.MaxTCPPort) {
		return fmt.Errorf("databases entry %q has an invalid published local port", alias)
	}

	if cloud := proxy.CloudSQL; cloud != nil {
		if !ValidName(cloud.Project) || !ValidName(cloud.Region) || !ValidName(cloud.Instance) {
			return fmt.Errorf(
				"databases entry %q needs a Cloud SQL project, region, and instance",
				alias,
			)
		}

		if cloud.CredentialsFile != "" && !localPath(cloud.CredentialsFile) {
			return fmt.Errorf(
				"databases entry %q needs a relative Cloud SQL credentials path",
				alias,
			)
		}
	}

	if kube := proxy.Kubernetes; kube != nil &&
		(!ValidName(kube.Target) || kube.Port < 1 || kube.Port > workload.MaxTCPPort) {
		return fmt.Errorf(
			"databases entry %q needs a Kubernetes target and port for its proxy",
			alias,
		)
	}

	if kube := proxy.Kubernetes; kube != nil && kube.Namespace != "" &&
		!validDNSLabel(kube.Namespace, 63) {
		return fmt.Errorf(
			"databases entry %q needs a Kubernetes namespace for its proxy that is a lowercase DNS label of up to 63 characters",
			alias,
		)
	}

	if tunnel := proxy.SSH; tunnel != nil {
		if !ValidSSHDestination(tunnel.Server) {
			return fmt.Errorf(
				"databases entry %q needs an SSH server as [USER@]HOST, such as deploy@app1.example.com, for its proxy; "+
					"set the SSH port and other options in your SSH config",
				alias,
			)
		}

		if tunnel.Port < 0 || tunnel.Port > workload.MaxTCPPort {
			return fmt.Errorf(
				"databases entry %q has an invalid local port for its SSH proxy",
				alias,
			)
		}
	}

	return nil
}

// sshDestination matches an SSH server as [USER@]HOST, where HOST is a host
// name, an address or a Host of the SSH config. It never starts with "-",
// which ssh would read as an option.
var sshDestination = regexp.MustCompile(
	`^([A-Za-z0-9._][A-Za-z0-9._-]*@)?[A-Za-z0-9_][A-Za-z0-9._:-]*$`,
)

// ValidSSHDestination reports whether server is an SSH server as
// [USER@]HOST. A host with a colon must be an IPv6 address: ssh does not
// read HOST:PORT.
func ValidSSHDestination(server string) bool {
	if !sshDestination.MatchString(server) {
		return false
	}

	host := server[strings.LastIndex(server, "@")+1:]

	return !strings.Contains(host, ":") || net.ParseIP(host) != nil
}

// Secret tells where the value of a secret is stored, and how `taito-go
// secret generate` makes a new one. Set at most one store: a secret that
// sets none is stored in `secretDefaults.store`, and the settings of its
// store that it does not set come from `secretDefaults`, so `{}` is a
// whole entry. The store settings may name the secret with
// `${secret.name}`, `${secret.group}` and `${secret.property}`. Google,
// Kubernetes, AWS and plugin stores are remote stores, which a command
// reaches only when `--env` is given; `file` is local.
type Secret struct {
	// Kubernetes stores the value in a key of a Kubernetes secret in the
	// namespace of the `kubernetes` section, or in its own `namespace`.
	Kubernetes *KubernetesSecret `yaml:"kubernetes"`
	// Google stores the value in Google Secret Manager.
	Google *GoogleSecret `yaml:"google"`
	// AWS stores the value in AWS Secrets Manager, or in the SSM Parameter
	// Store with `parameterStore`.
	AWS *AWSSecret `yaml:"aws,omitempty"`
	// File stores the value in a file of the project, such as one under the
	// `secrets` directory that the Bash version of Taito CLI uses for the
	// local environment. Keep the file out of Git.
	File *FileSecret `yaml:"file"`
	// Plugin stores the value in a secret store that a plugin of `plugins`
	// provides with `providers.secretStore` in its manifest, such as a
	// company vault.
	Plugin *PluginSecret `yaml:"plugin,omitempty"`
	// Type tells how `taito-go secret generate` makes a value: `string`,
	// letters and digits with one symbol; `words`, words joined with
	// hyphens; `uuid`; `manual`, a value that you type twice, without
	// echo, in a terminal; `file`, the contents of a file that you name,
	// such as a service account key; `htpasswd`, user names with bcrypt
	// hashes of their passwords, one per line, as web servers read them
	// for basic authentication; `htpasswd-plain`, the same with the
	// passwords as they are, marked `{PLAIN}`; or `csrkey`, a new RSA
	// private key, with its certificate signing request written to a file
	// for the certificate authority. A secret that sets nothing else may
	// be written as its type alone, such as `api-key: manual`. Without a
	// type the command makes a random string of 40 characters for a
	// secret that has no value, asks for the new value with `--replace`,
	// and leaves the secret out with `--all`.
	Type string `yaml:"type,omitempty" schema:"short,enum=string|words|uuid|manual|file|htpasswd|htpasswd-plain|csrkey"`
	// Length is the number of characters of a string, from 1 to 4096, the
	// number of words, from 1 to 256, or the shortest value that you may
	// type for manual. The other types take none. It needs `type`.
	Length int `yaml:"length,omitempty" schema:"min=0,max=4096" default:"40 characters, 6 words, 8 characters for manual"`
	// Domain is the domain name of the certificate signing request of a
	// `csrkey` secret, such as `www.example.com` or `*.example.com`.
	// Without it, `taito-go secret generate` asks for it in a terminal.
	Domain string `yaml:"domain,omitempty" schema:"pattern=noSpace"`
	// Subject holds the other fields of the subject of the certificate
	// signing request of a `csrkey` secret: `country`, `province`,
	// `locality`, `organization`, `organizationalUnit` and `email`.
	Subject map[string]string `yaml:"subject,omitempty" schema:"keyenum=country|province|locality|organization|organizationalUnit|email"`

	// Inherited tells that the environment takes the secret from the base
	// settings: neither environments.ENV.secrets nor the secretDefaults of
	// the environment set where it is. SharedWith names the other
	// environments, comma-separated, in which the secret is the same value
	// in the same store. Both are set by MarkShared.
	Inherited  bool   `yaml:"-" json:"-"`
	SharedWith string `yaml:"-" json:"-"`
	// FromDefaults lists the settings that the secret took from
	// secretDefaults, such as store and google.project.
	FromDefaults []string `yaml:"-" json:"-"`
}

// SecretGenerate tells how `taito-go secret generate` makes the value of a
// secret: the type, length, domain and subject of its entry.
type SecretGenerate struct {
	Type    string
	Length  int
	Domain  string
	Subject map[string]string
}

// Generate returns how the value of the secret is made, or nil for a
// secret that sets no type.
func (ref Secret) Generate() *SecretGenerate {
	if ref.Type == "" {
		return nil
	}

	return &SecretGenerate{
		Type: ref.Type, Length: ref.Length, Domain: ref.Domain, Subject: ref.Subject,
	}
}

// The kinds of generated values. The enum of the schema tag of Secret.Type
// repeats them.
var secretGenerateTypes = []string{
	"string", "words", "uuid", "manual", "file", "htpasswd", "htpasswd-plain", "csrkey",
}

// SecretSubjectFields are the keys of subject.
var SecretSubjectFields = []string{
	"country", "province", "locality", "organization", "organizationalUnit", "email",
}

// Manual tells whether the value is typed by hand.
func (generate *SecretGenerate) Manual() bool {
	return generate != nil && generate.Type == "manual"
}

// Random tells whether Taito makes the value itself, without a person or
// a file: a string, words or a UUID.
func (generate *SecretGenerate) Random() bool {
	return generate == nil || slices.Contains([]string{"string", "words", "uuid"}, generate.Type)
}

// Htpasswd tells whether the value is a list of users and passwords.
func (generate *SecretGenerate) Htpasswd() bool {
	return generate != nil && (generate.Type == "htpasswd" || generate.Type == "htpasswd-plain")
}

// ManualLength is the shortest value that may be typed for a manual secret.
func (generate *SecretGenerate) ManualLength() int {
	if generate == nil || generate.Length == 0 {
		return 8
	}

	return generate.Length
}

// Method describes how the value is made, such as "string of 40
// characters", for plans and messages.
func (generate *SecretGenerate) Method() string {
	kind, length := "string", 0

	if generate != nil {
		kind, length = generate.Type, generate.Length
	}

	switch kind {
	case "words":
		return fmt.Sprintf("%d words", cmp.Or(length, 6))
	case "uuid":
		return "UUID"
	case "manual":
		return fmt.Sprintf("typed by hand, at least %d characters", generate.ManualLength())
	case "file":
		return "contents of a file"
	case "htpasswd":
		return "users and passwords, hashed with bcrypt"
	case "htpasswd-plain":
		return "users and passwords, in plain text"
	case "csrkey":
		if generate.Domain != "" {
			return "private key and certificate request for " + generate.Domain
		}

		return "private key and certificate request"
	default:
		return fmt.Sprintf("string of %d characters", cmp.Or(length, 40))
	}
}

// AWSSecret is a secret of AWS Secrets Manager or a parameter of the SSM
// Parameter Store, which Taito reads and writes with the aws command-line
// tool. The value goes to aws on stdin, and a file value must be text.
type AWSSecret struct {
	// Region is the AWS region of the secret, such as `eu-west-1`.
	// Required, on the secret or in `secretDefaults`.
	Region string `yaml:"region" schema:"pattern=name"`
	// Name is the name of the secret, or of the parameter, such as
	// `/shop/prod/api-key`. Required, on the secret or in
	// `secretDefaults`.
	Name string `yaml:"name"`
	// Profile is the credential profile of the aws tool. It is left out
	// when `AWS_ACCESS_KEY_ID` holds a key, such as in CI.
	Profile string `yaml:"profile,omitempty" schema:"pattern=noSpace" default:"the credentials that aws finds by itself"`
	// ParameterStore keeps the value in the SSM Parameter Store as a
	// SecureString parameter, instead of in Secrets Manager.
	ParameterStore bool `yaml:"parameterStore,omitempty"`
}

// awsSecretName matches the names that both Secrets Manager and the
// Parameter Store accept, without a leading "-", which aws would read as an
// option.
var awsSecretName = regexp.MustCompile(`^[A-Za-z0-9/_.][A-Za-z0-9/_.+=@-]{0,511}$`)

// FileSecret is a file that holds the value of a secret, exactly as
// stored: `taito-go secret write` adds no newline.
type FileSecret struct {
	// Path is the file, relative to the project root, such as
	// `secrets/local/api-key`. It must stay inside the project. Taito
	// creates the file with mode 0600, and its directory with mode 0700.
	// Required, on the secret or in `secretDefaults`.
	Path string `yaml:"path" schema:"pattern=relativePath"`
}

// PluginSecret is a secret in the store of a plugin. Taito runs the
// provider executable of the store with the operation (read, write or
// delete) as its last argument, and passes the name and the value as JSON
// on stdin and stdout, never in arguments.
type PluginSecret struct {
	// Store is the name of the store in `providers.secretStore` of a plugin
	// that applies to the environment, or `PLUGIN/STORE` when several
	// plugins have a store of that name. Required, on the secret or in
	// `secretDefaults`.
	Store string `yaml:"store" schema:"pattern=pluginStore"`
	// Name is the name of the secret in the store.
	Name string `yaml:"name,omitempty" schema:"pattern=noSpace" default:"the name of the secret entry"`
	// Location is passed to the store with every request, such as the path
	// of a vault.
	Location string `yaml:"location,omitempty"`
}

// pluginStorePattern matches STORE and PLUGIN/STORE.
var pluginStorePattern = regexp.MustCompile(`^([a-z0-9][a-z0-9_-]*/)?[a-z0-9][a-z0-9_-]*$`)

// StoreName is the name of the secret in its store: name, or the name of
// the secret entry.
func (plugin *PluginSecret) StoreName(alias string) string {
	return cmp.Or(plugin.Name, alias)
}

// settings describes the store settings of ref that identify the secret,
// such as project "acme", name "api-key", for messages.
func (ref Secret) settings() string {
	switch {
	case ref.Kubernetes != nil:
		return fmt.Sprintf("name %q, key %q", ref.Kubernetes.Name, ref.Kubernetes.Key)
	case ref.Google != nil:
		return fmt.Sprintf("project %q, name %q", ref.Google.Project, ref.Google.Name)
	case ref.AWS != nil:
		return fmt.Sprintf("region %q, name %q", ref.AWS.Region, ref.AWS.Name)
	case ref.File != nil:
		return fmt.Sprintf("path %q", ref.File.Path)
	case ref.Plugin != nil:
		return fmt.Sprintf("store %q, name %q", ref.Plugin.Store, ref.Plugin.Name)
	}

	return ""
}

// missingSettings lists the required settings of the store of ref that
// are not set, such as google.project.
func (ref Secret) missingSettings() []string {
	var missing []string

	check := func(name, value string) {
		if value == "" {
			missing = append(missing, name)
		}
	}

	switch {
	case ref.Kubernetes != nil:
		check("kubernetes.name", ref.Kubernetes.Name)
		check("kubernetes.key", ref.Kubernetes.Key)
	case ref.Google != nil:
		check("google.project", ref.Google.Project)
		check("google.name", ref.Google.Name)
	case ref.AWS != nil:
		check("aws.region", ref.AWS.Region)
		check("aws.name", ref.AWS.Name)
	case ref.File != nil:
		check("file.path", ref.File.Path)
	case ref.Plugin != nil:
		check("plugin.store", ref.Plugin.Store)
	}

	return missing
}

// RemoteStore names the store of a secret that is not on this computer,
// such as "Google Secret Manager", or is empty for a local store.
func (ref Secret) RemoteStore() string {
	switch {
	case ref.Google != nil:
		return "Google Secret Manager"
	case ref.Kubernetes != nil:
		return "a Kubernetes secret"
	case ref.AWS != nil && ref.AWS.ParameterStore:
		return "the AWS SSM Parameter Store"
	case ref.AWS != nil:
		return "AWS Secrets Manager"
	case ref.Plugin != nil:
		// The store may be anywhere, so it counts as remote.
		return fmt.Sprintf("the plugin secret store %q", ref.Plugin.Store)
	}

	return ""
}

// Store names the store of the secret, such as "Google Secret Manager" or
// "a file", for plans and messages.
func (ref Secret) Store() string {
	if ref.File != nil {
		return "a file"
	}

	return ref.RemoteStore()
}

// KubernetesSecret is a key of a Kubernetes secret.
type KubernetesSecret struct {
	// Name is the name of the Kubernetes secret. Required, on the secret
	// or in `secretDefaults`.
	Name string `yaml:"name" schema:"pattern=name"`
	// Key is the key of the value in the secret. Required, on the secret
	// or in `secretDefaults`.
	Key string `yaml:"key" schema:"pattern=name"`
	// Namespace is the Kubernetes namespace of the secret, for a secret
	// that is shared from another namespace than `kubernetes.namespace`.
	// Taito only reads a secret of another namespace: `taito-go secret
	// write`, `generate` and `remove` refuse it.
	Namespace string `yaml:"namespace,omitempty" schema:"pattern=dnsLabel,maxLength=63" default:"kubernetes.namespace"`
}

// GoogleSecret is a secret of Google Secret Manager. Taito reads its
// latest version.
type GoogleSecret struct {
	// Project is the Google Cloud project of the secret. Required, on the
	// secret or in `secretDefaults`.
	Project string `yaml:"project" schema:"pattern=name"`
	// Name is the name of the secret. Required, on the secret or in
	// `secretDefaults`.
	Name string `yaml:"name" schema:"pattern=name"`
}

// The database dialects and PostgreSQL TLS modes. The enum lists of the
// schema tags repeat them; a test compares them.
var (
	databaseDialects = []string{"postgres", "mysql"}
	postgresTLSModes = []string{"disable", "allow", "prefer", "require", "verify-ca", "verify-full"}
)

func validateDatabases(databases map[string]Database, secrets map[string]Secret) error {
	return validateEach(
		databases,
		"database",
		[]string{"databases"},
		func(db Database, alias string) error {
			return db.validate(alias, secrets)
		},
	)
}

// MigrateOperations are the commands of `taito-go database migrate`, the
// keys of databases.NAME.migrate. The keyenum of the schema tag repeats
// them.
var MigrateOperations = []string{"deploy", "revert", "status", "verify", "rebase", "log", "add"}

// Created tells whether environment apply creates the database.
func (db Database) Created() bool { return db.Create != nil && *db.Create }

func (db Database) validate(alias string, secrets map[string]Secret) error {
	if !slices.Contains(databaseDialects, db.Dialect) {
		return fmt.Errorf("databases entry %q needs a dialect of postgres or mysql", alias)
	}

	for _, operation := range slices.Sorted(maps.Keys(db.Migrate)) {
		if !slices.Contains(MigrateOperations, operation) {
			return fmt.Errorf(
				"databases entry %q has an unknown migrate command %q; the commands are %s",
				alias,
				operation,
				strings.Join(MigrateOperations, ", "),
			)
		}

		if !ValidName(db.Migrate[operation]) {
			return fmt.Errorf(
				"databases entry %q needs the name of a task in migrate.%s",
				alias,
				operation,
			)
		}
	}

	if db.InitFile != "" && !localPath(db.InitFile) {
		return fmt.Errorf(
			"databases entry %q needs an initFile relative to the project root",
			alias,
		)
	}

	if strings.TrimSpace(db.Host) == "" || strings.TrimSpace(db.Name) == "" {
		return fmt.Errorf("databases entry %q requires host and name", alias)
	}

	// A client reads a name with = or a URI scheme as connection settings,
	// which would select another server than host.
	if strings.Contains(db.Name, "=") || strings.Contains(db.Name, "://") ||
		strings.ContainsFunc(db.Name, isSpace) || strings.ContainsRune(db.Name, 0) {
		return fmt.Errorf(
			"databases entry %q needs a name without whitespace, = or ://: "+
				"the name of the database, not a connection string",
			alias,
		)
	}

	if db.Port < 0 || db.Port > workload.MaxTCPPort {
		return fmt.Errorf(
			"databases entry %q needs TCP ports from 0 (the default) to %d",
			alias,
			workload.MaxTCPPort,
		)
	}

	roles := db.Roles

	for _, value := range []string{
		db.User, db.MasterUser,
		roles.App.User, roles.Manager.User, roles.Viewer.User, roles.Default.User,
	} {
		if strings.ContainsFunc(value, isSpace) || strings.ContainsRune(value, 0) {
			return fmt.Errorf(
				"databases entry %q needs users without whitespace",
				alias,
			)
		}
	}

	if db.PasswordEnv != "" && !environmentVariableName.MatchString(db.PasswordEnv) {
		return fmt.Errorf("databases entry %q has an invalid passwordEnv variable", alias)
	}

	if db.PasswordSecret != "" {
		if _, found := secrets[db.PasswordSecret]; !found || db.PasswordEnv != "" {
			return fmt.Errorf(
				"databases entry %q needs a configured passwordSecret and no passwordEnv",
				alias,
			)
		}
	}

	if err := db.validateRoles(alias, secrets); err != nil {
		return err
	}

	if db.MigrationsDirectory != "" && !localPath(db.MigrationsDirectory) {
		return fmt.Errorf("databases entry %q needs a relative migrations directory", alias)
	}

	if db.MaintenanceDatabase != "" && db.Dialect != "postgres" {
		return fmt.Errorf(
			"databases entry %q can only set maintenanceDatabase for PostgreSQL",
			alias,
		)
	}

	if db.Locale != "" && db.Dialect != "postgres" {
		return fmt.Errorf("databases entry %q can only set locale for PostgreSQL", alias)
	}

	if db.Locale != "" && !database.LocalePattern.MatchString(db.Locale) {
		return fmt.Errorf(
			"databases entry %q has an invalid locale %q: use letters, digits, _, ., @ and -, such as fi_FI.UTF-8",
			alias,
			db.Locale,
		)
	}

	if err := db.Proxy.validate(alias); err != nil {
		return err
	}

	if tls := db.MySQLTLS; tls != nil {
		if db.Dialect != "mysql" || tls.CA == "" && tls.CASecret == "" || !tls.validPaths() {
			return fmt.Errorf(
				"databases entry %q needs a relative CA path or a caSecret, and a paired certificate and key, for MySQL TLS",
				alias,
			)
		}

		if err := tls.validateSecrets(alias, "mysqlTLS", secrets); err != nil {
			return err
		}
	}

	if tls := db.PostgresTLS; tls != nil {
		if db.Dialect != "postgres" || !tls.validPaths() {
			return fmt.Errorf("databases entry %q needs valid PostgreSQL TLS paths", alias)
		}

		if err := tls.validateSecrets(alias, "postgresTLS", secrets); err != nil {
			return err
		}

		if !slices.Contains(postgresTLSModes, tls.Mode) {
			return fmt.Errorf(
				"databases entry %q has an invalid PostgreSQL TLS mode %q",
				alias,
				tls.Mode,
			)
		}
	}

	return nil
}

// validateRoles checks the password settings of the master user and the
// roles, and that the users Taito creates are named and distinct.
func (db Database) validateRoles(alias string, secrets map[string]Secret) error {
	// password checks a pair of settings, named by the setting of the
	// variable; the one of the secret has the same prefix.
	password := func(setting, env, secret string) error {
		if env != "" && !environmentVariableName.MatchString(env) {
			return fmt.Errorf("databases entry %q has an invalid %s variable", alias, setting)
		}

		if secret == "" {
			return nil
		}

		if _, found := secrets[secret]; !found || env != "" {
			return fmt.Errorf("databases entry %q needs a configured %sSecret and no %s",
				alias, strings.TrimSuffix(setting, "Env"), setting)
		}

		return nil
	}

	if err := password(
		"masterPasswordEnv",
		db.MasterPasswordEnv,
		db.MasterPasswordSecret,
	); err != nil {
		return err
	}

	if (db.MasterPasswordEnv != "" || db.MasterPasswordSecret != "") && db.MasterUser == "" {
		return fmt.Errorf("databases entry %q needs masterUser with a master password", alias)
	}

	users := map[string]bool{}

	for _, role := range []struct {
		name string
		DatabaseRole
	}{{"manager", db.Roles.Manager}, {"app", db.Roles.App}, {"viewer", db.Roles.Viewer}, {"default", db.Roles.Default}} {
		if err := password(
			"roles."+role.name+".passwordEnv",
			role.PasswordEnv,
			role.PasswordSecret,
		); err != nil {
			return err
		}

		if err := password(
			"roles."+role.name+".connectPasswordEnv",
			role.ConnectPasswordEnv,
			role.ConnectPasswordSecret,
		); err != nil {
			return err
		}

		if role.Managed() && (role.ConnectPasswordEnv != "" || role.ConnectPasswordSecret != "") {
			return fmt.Errorf(
				"databases entry %q sets both a password and a connect password for roles.%s; "+
					"use passwordEnv or passwordSecret for a user that Taito creates, and the connect settings for one that exists",
				alias,
				role.name,
			)
		}

		if !role.Managed() {
			if role.HasPassword() && role.User == "" {
				return fmt.Errorf(
					"databases entry %q needs roles.%s.user with its connect password",
					alias,
					role.name,
				)
			}

			continue
		}

		switch {
		case role.name == "default":
			return fmt.Errorf(
				"databases entry %q cannot set a password for roles.default; Taito creates the manager, app and viewer",
				alias,
			)
		case role.User == "":
			return fmt.Errorf(
				"databases entry %q needs roles.%s.user with its password",
				alias,
				role.name,
			)
		case users[role.User] || role.User == db.MasterUser:
			return fmt.Errorf(
				"databases entry %q needs a user of its own for roles.%s",
				alias,
				role.name,
			)
		case !db.Roles.Manager.Managed():
			return fmt.Errorf(
				"databases entry %q needs a password for roles.manager, which creates the database, to create roles.%s",
				alias,
				role.name,
			)
		}

		users[role.User] = true
	}

	return nil
}

// validPaths reports whether the files of tls are relative paths, the
// certificate comes with a key, each from a file or a secret.
func (tls DatabaseTLS) validPaths() bool {
	if (tls.Certificate == "" && tls.CertificateSecret == "") !=
		(tls.Key == "" && tls.KeySecret == "") {
		return false
	}

	for _, path := range []string{tls.CA, tls.Certificate, tls.Key} {
		if path != "" && !localPath(path) {
			return false
		}
	}

	return true
}

// validateSecrets checks that each file of tls comes from a path or a
// secret, not both, and that each secret is one of secrets. setting is the
// key of tls in the database entry, such as postgresTLS.
func (tls DatabaseTLS) validateSecrets(
	alias, setting string,
	secrets map[string]Secret,
) error {
	for _, file := range tls.Files() {
		if file.Path != "" && file.Secret != "" {
			return fmt.Errorf(
				"databases entry %q sets both %s.%s and %s.%sSecret; keep one",
				alias, setting, file.Setting, setting, file.Setting,
			)
		}

		if _, found := secrets[file.Secret]; file.Secret != "" && !found {
			return fmt.Errorf(
				"databases entry %q names secret %q in %s.%sSecret, which secrets does not configure",
				alias,
				file.Secret,
				setting,
				file.Setting,
			)
		}
	}

	return nil
}

// TLSFile is one of the files of DatabaseTLS: its setting, such as ca, and
// its path or the secret that holds it.
type TLSFile struct {
	Setting, Path, Secret string
}

// Files returns the CA, the certificate and the key of tls, in that order.
func (tls DatabaseTLS) Files() []TLSFile {
	return []TLSFile{
		{Setting: "ca", Path: tls.CA, Secret: tls.CASecret},
		{Setting: "certificate", Path: tls.Certificate, Secret: tls.CertificateSecret},
		{Setting: "key", Path: tls.Key, Secret: tls.KeySecret},
	}
}

func validateSecrets(secrets map[string]Secret, defaults *SecretDefaults) error {
	return validateEach(
		secrets,
		"secret",
		[]string{"secrets"},
		func(ref Secret, alias string) error {
			return ref.validate(alias, defaults)
		},
	)
}

func (ref Secret) validate(alias string, defaults *SecretDefaults) error {
	var stores []string

	for index, set := range []bool{ref.Kubernetes != nil, ref.Google != nil, ref.AWS != nil, ref.File != nil, ref.Plugin != nil} {
		if set {
			stores = append(stores, secretStores[index])
		}
	}

	switch {
	case len(stores) == 0 && (defaults == nil || defaults.Store == ""):
		return fmt.Errorf(
			"secrets entry %q needs a store: set one of kubernetes, google, aws, file and plugin, "+
				"or secretDefaults.store",
			alias,
		)
	case len(stores) == 0:
		// checkSecretDefaults reports a store that is not known.
		return nil
	case len(stores) > 1:
		return fmt.Errorf(
			"secrets entry %q sets more than one store (%s); keep one",
			alias,
			strings.Join(stores, ", "),
		)
	}

	// The settings that come from secretDefaults are fixed there.
	hint := ""

	if slices.ContainsFunc(ref.FromDefaults, func(taken string) bool {
		return strings.HasPrefix(taken, stores[0]+".")
	}) {
		hint = fmt.Sprintf(" (with secretDefaults.%s: %s)", stores[0], ref.settings())
	}

	if missing := ref.missingSettings(); len(missing) > 0 {
		return fmt.Errorf(
			"secrets entry %q needs %s: set it on the secret or in secretDefaults.%s",
			alias,
			strings.Join(missing, " and "),
			stores[0],
		)
	}

	if file := ref.File; file != nil && !localPath(file.Path) {
		return fmt.Errorf(
			"secrets entry %q needs a file path inside the project, relative to its root%s",
			alias,
			hint,
		)
	}

	if kube := ref.Kubernetes; kube != nil && (!ValidName(kube.Name) || !ValidName(kube.Key)) {
		return fmt.Errorf(
			"secrets entry %q needs a valid Kubernetes secret name and key%s",
			alias,
			hint,
		)
	}

	if kube := ref.Kubernetes; kube != nil && kube.Namespace != "" &&
		!validDNSLabel(kube.Namespace, 63) {
		return fmt.Errorf(
			"secrets entry %q needs a Kubernetes namespace that is a lowercase DNS label of up to 63 characters%s",
			alias,
			hint,
		)
	}

	if google := ref.Google; google != nil &&
		(!ValidName(google.Project) || !ValidName(google.Name)) {
		return fmt.Errorf(
			"secrets entry %q needs a valid Google project and secret name%s",
			alias,
			hint,
		)
	}

	if aws := ref.AWS; aws != nil {
		if !ValidName(aws.Region) || !awsSecretName.MatchString(aws.Name) ||
			strings.HasSuffix(aws.Name, ".METHOD") {
			return fmt.Errorf(
				"secrets entry %q needs an AWS region and a secret name of letters, digits and /_.+=@-%s",
				alias,
				hint,
			)
		}

		if strings.ContainsFunc(aws.Profile, isSpace) || strings.HasPrefix(aws.Profile, "-") {
			return fmt.Errorf(
				"secrets entry %q needs an AWS profile name without whitespace",
				alias,
			)
		}
	}

	if plugin := ref.Plugin; plugin != nil {
		if !pluginStorePattern.MatchString(plugin.Store) {
			return fmt.Errorf(
				"secrets entry %q needs a plugin store name, STORE or PLUGIN/STORE%s",
				alias,
				hint,
			)
		}

		if strings.ContainsFunc(plugin.Name, isSpace) {
			return fmt.Errorf(
				"secrets entry %q needs a plugin secret name without whitespace",
				alias,
			)
		}
	}

	if ref.Type == "" && (ref.Length != 0 || ref.Domain != "" || len(ref.Subject) > 0) {
		return fmt.Errorf(
			"secrets entry %q sets length, domain or subject without a type; the types are %s",
			alias,
			strings.Join(secretGenerateTypes, ", "),
		)
	}

	if generate := ref.Generate(); generate != nil {
		if !slices.Contains(secretGenerateTypes, generate.Type) {
			return fmt.Errorf(
				"secrets entry %q needs a type of %s",
				alias,
				strings.Join(secretGenerateTypes, ", "),
			)
		}

		limit := map[string]int{"string": 4096, "words": 256, "manual": 4096}[generate.Type]

		if generate.Length < 0 || generate.Length > limit {
			if limit == 0 {
				return fmt.Errorf(
					"secrets entry %q: the type %s takes no length",
					alias,
					generate.Type,
				)
			}

			return fmt.Errorf(
				"secrets entry %q needs a length from 1 to %d for %s, or none",
				alias,
				limit,
				generate.Type,
			)
		}

		if generate.Type != "csrkey" && (generate.Domain != "" || len(generate.Subject) > 0) {
			return fmt.Errorf(
				"secrets entry %q: domain and subject are for the type csrkey",
				alias,
			)
		}

		for _, field := range slices.Sorted(maps.Keys(generate.Subject)) {
			if !slices.Contains(SecretSubjectFields, field) {
				return fmt.Errorf(
					"secrets entry %q has an unknown subject field %q; the fields are %s",
					alias,
					field,
					strings.Join(SecretSubjectFields, ", "),
				)
			}
		}
	}

	return nil
}

func (config config) validateReferences() error {
	problems := config.validateTerraformReferences()

	if config.Kubernetes == nil && len(config.Deployments.Helm) != 0 {
		problems = append(
			problems,
			entry(
				errors.New("deployments.helm requires kubernetes.context and kubernetes.namespace"),
				"deployments",
				"helm",
			),
		)
	}

	for _, alias := range slices.Sorted(maps.Keys(config.Secrets)) {
		if config.Kubernetes == nil && config.Secrets[alias].Kubernetes != nil {
			problem := fmt.Errorf(
				"secrets entry %q requires kubernetes.context and kubernetes.namespace",
				alias,
			)
			problems = append(problems, entry(problem, "secrets", alias))
		}
	}

	for _, alias := range slices.Sorted(maps.Keys(config.Databases)) {
		proxy := config.Databases[alias].Proxy

		if proxy == nil || proxy.Kubernetes == nil {
			continue
		}

		path := []string{"databases", alias, "proxy", "kubernetes"}

		if config.Kubernetes == nil {
			problems = append(
				problems,
				entry(
					fmt.Errorf(
						"database proxy %q requires kubernetes.context and kubernetes.namespace",
						alias,
					),
					path...),
			)
		} else if _, err := config.Kubernetes.Target(proxy.Kubernetes.Target); err != nil {
			problems = append(
				problems,
				entry(fmt.Errorf("database proxy %q: %w", alias, err), path...),
			)
		}
	}

	return errors.Join(problems...)
}

func (db Database) TCPPort() int {
	if db.Port != 0 {
		return db.Port
	}

	if db.Dialect == "mysql" {
		return 3306
	}

	return 5432
}
