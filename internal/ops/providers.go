package ops

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/TaitoUnited/taito-go/internal/aws"
	"github.com/TaitoUnited/taito-go/internal/cliname"
	"github.com/TaitoUnited/taito-go/internal/cloudrun"
	"github.com/TaitoUnited/taito-go/internal/database"
	"github.com/TaitoUnited/taito-go/internal/gcloud"
	"github.com/TaitoUnited/taito-go/internal/kube"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/secret"
)

// Providers builds provider clients for a resolved configuration.
type Providers struct {
	Runner process.Runner
	// Output receives provider output that is not a command's own.
	Output io.Writer
	// LookupEnv reads password variables. It defaults to os.LookupEnv.
	LookupEnv func(string) (string, bool)
	// Trace receives what a provider does without running a command, such
	// as reading a secret file, with --verbose. Nil prints nothing.
	Trace io.Writer
	// SecretFiles is where a command that runs writes the secrets that a
	// tool reads as files, such as the TLS certificates of a database. Nil,
	// as in a plan, reads no such secret and names files in
	// SecretFilesPlaceholder.
	SecretFiles *SecretFiles
}

func (providers Providers) lookupEnv(name string) (string, bool) {
	if providers.LookupEnv != nil {
		return providers.LookupEnv(name)
	}

	return os.LookupEnv(name)
}

// kubernetesSecretScope returns the Kubernetes scope of the secret ref:
// that of config, in the namespace of the secret when it sets one.
func (providers Providers) kubernetesSecretScope(
	config project.Effective,
	ref *project.KubernetesSecret,
) (kube.Scope, error) {
	scope, err := providers.Kubernetes(config)

	if err == nil && ref.Namespace != "" {
		scope.Namespace = ref.Namespace
	}

	return scope, err
}

// Kubernetes returns the Kubernetes scope configured for config.
func (providers Providers) Kubernetes(config project.Effective) (kube.Scope, error) {
	if config.Kubernetes == nil {
		return kube.Scope{}, fmt.Errorf(
			"configure kubernetes.context and kubernetes.namespace in %s",
			config.Path,
		)
	}

	if err := remoteScope(
		config,
		fmt.Sprintf("Kubernetes context %q", config.Kubernetes.Context),
	); err != nil {
		return kube.Scope{}, err
	}

	return kube.Scope{
		Context:   config.Kubernetes.Context,
		Namespace: config.Kubernetes.Namespace,
		Directory: config.Directory,
		Streams:   process.Terminal(providers.Output),
		Runner:    providers.Runner,
	}, nil
}

// CloudRun returns the Cloud Run client configured for config.
func (providers Providers) CloudRun(config project.Effective) (cloudrun.Client, error) {
	if config.CloudRun == nil {
		return cloudrun.Client{}, fmt.Errorf(
			"configure cloudRun in %s to use the host Cloud Run commands",
			config.Path,
		)
	}

	if err := remoteScope(
		config,
		fmt.Sprintf("Cloud Run project %q", config.CloudRun.Project),
	); err != nil {
		return cloudrun.Client{}, err
	}

	return cloudrun.Client{
		Client: gcloud.Client{
			Directory: config.Directory,
			Runner:    providers.Runner,
			Streams:   process.Terminal(providers.Output),
		},
		Project: config.CloudRun.Project,
		Region:  config.CloudRun.Region,
	}, nil
}

func (providers Providers) google(config project.Effective, project string) secret.Google {
	return secret.Google{
		Client:  gcloud.Client{Directory: config.Directory, Runner: providers.Runner},
		Project: project,
	}
}

// aws returns the client of a secret in AWS Secrets Manager or the SSM
// Parameter Store. Like Taito CLI (Bash), it leaves the profile out when
// AWS_ACCESS_KEY_ID holds a key, such as in CI, where --profile would
// take precedence over the key.
func (providers Providers) aws(store *project.AWSSecret) secret.AWS {
	client := aws.Client{Runner: providers.Runner, Region: store.Region, Profile: store.Profile}

	if key, _ := providers.lookupEnv("AWS_ACCESS_KEY_ID"); key != "" {
		client.Profile = ""
	}

	return secret.AWS{Client: client, SSM: store.ParameterStore}
}

// ReadSecret reads the secret with the given alias from its provider.
func (providers Providers) ReadSecret(
	ctx context.Context,
	config project.Effective,
	alias string,
) ([]byte, error) {
	value, found, err := providers.FindSecret(ctx, config, alias)

	if err != nil {
		return nil, err
	}

	if !found {
		if path, file, _ := SecretFile(config, alias); file {
			return nil, fmt.Errorf(
				"secret %q has no file at %s; store a value with '"+cliname.Command+" secret write --create %s' or '"+cliname.Command+" secret generate %s'",
				alias,
				relativeSecretFile(config, path),
				alias,
				alias,
			)
		}

		env := ""

		if !config.Implicit {
			env = " --env " + config.Environment
		}

		return nil, fmt.Errorf(
			"secret %q has no value in %s; store one with '"+cliname.Command+" secret generate%s %s' or '"+cliname.Command+" secret write%s %s'",
			alias,
			config.Secrets[alias].Store(),
			env,
			alias,
			env,
			alias,
		)
	}

	return value, nil
}

// FindSecret reads the secret with the given alias from its provider, and
// tells whether it has a value there.
func (providers Providers) FindSecret(
	ctx context.Context,
	config project.Effective,
	alias string,
) ([]byte, bool, error) {
	ref, err := secretRef(config, alias, readPurpose)

	if err != nil {
		return nil, false, err
	}

	if ref.File != nil {
		return providers.readSecretFile(config, alias, ref.File)
	}

	if kube := ref.Kubernetes; kube != nil {
		scope, err := providers.kubernetesSecretScope(config, kube)

		if err != nil {
			return nil, false, err
		}

		client := secret.Kubernetes{Scope: scope}
		values, _, err := client.Read(ctx, kube.Name)

		if err != nil {
			return nil, false, err
		}

		value, found := values[kube.Key]

		return value, found, nil
	}

	if store := ref.AWS; store != nil {
		value, err := providers.aws(store).Read(ctx, store.Name)

		return []byte(value), value != "", err
	}

	if plugin := ref.Plugin; plugin != nil {
		store, err := providers.pluginStore(config, alias, plugin)

		if err != nil {
			return nil, false, err
		}

		return store.Find(ctx, "", plugin.StoreName(alias))
	}

	if ref.Google == nil {
		return nil, false, noSecretProvider(config, alias)
	}

	client := providers.google(config, ref.Google.Project)

	return client.Read(ctx, ref.Google.Name)
}

// SecretCommand returns the provider command that reads the secret with
// the given alias, or the one that writes it, for plans. The write command
// reads the new value on stdin.
func (providers Providers) SecretCommand(
	config project.Effective,
	alias string,
	write bool,
) (process.Command, error) {
	purpose := readPurpose

	if write {
		purpose = "write it"
	}

	ref, err := secretRef(config, alias, purpose)

	if err != nil {
		return process.Command{}, err
	}

	if ref.File != nil {
		return process.Command{}, fmt.Errorf(
			"secret %q is stored in a file, which no command reads; see SecretFile",
			alias,
		)
	}

	if kube := ref.Kubernetes; kube != nil {
		scope, err := providers.kubernetesSecretScope(config, kube)

		if err != nil {
			return process.Command{}, err
		}

		client := secret.Kubernetes{Scope: scope}

		if write {
			return client.PatchCommand(kube.Name), nil
		}

		return client.ReadCommand(kube.Name), nil
	}

	if store := ref.AWS; store != nil {
		client := providers.aws(store)

		if write {
			return client.PutCommand(), nil
		}

		return client.ReadCommand(store.Name), nil
	}

	if plugin := ref.Plugin; plugin != nil {
		store, err := providers.pluginStore(config, alias, plugin)

		if err != nil {
			return process.Command{}, err
		}

		if write {
			return store.Operation("write"), nil
		}

		return store.Operation("read"), nil
	}

	if ref.Google == nil {
		return process.Command{}, noSecretProvider(config, alias)
	}

	client := providers.google(config, ref.Google.Project)

	if write {
		return client.AddCommand(ref.Google.Name), nil
	}

	return client.ReadCommand(ref.Google.Name), nil
}

// noSecretProvider is the error of a secret target without a provider.
func noSecretProvider(config project.Effective, alias string) error {
	return fmt.Errorf("secret target %q has no provider in %s", alias, config.Path)
}

// SecretVariable reads a secret for use as an environment variable value.
func (providers Providers) SecretVariable(
	ctx context.Context,
	config project.Effective,
	alias string,
) (string, error) {
	value, err := providers.ReadSecret(ctx, config, alias)

	if err != nil {
		return "", err
	}

	text := string(value)

	if strings.ContainsRune(text, 0) {
		return "", fmt.Errorf(
			"secret %q contains a null byte and cannot be used as an environment variable",
			alias,
		)
	}

	return text, nil
}

// WriteSecret replaces the value of the secret with the given alias. With
// create it first creates a secret that its provider does not have.
func (providers Providers) WriteSecret(
	ctx context.Context,
	config project.Effective,
	alias string,
	value []byte,
	create bool,
) error {
	ref, err := secretRef(config, alias, "write it")

	if err != nil {
		return err
	}

	if ref.File != nil {
		return providers.writeSecretFile(config, alias, ref.File, value, create)
	}

	if kube := ref.Kubernetes; kube != nil {
		scope, err := providers.kubernetesSecretScope(config, kube)

		if err != nil {
			return err
		}

		client := secret.Kubernetes{Scope: scope, ExistingNamespace: true}

		return client.Write(ctx, kube.Name, map[string][]byte{kube.Key: value}, create)
	}

	if store := ref.AWS; store != nil {
		// The aws tool takes the value as a JSON string.
		if !utf8.Valid(value) {
			return fmt.Errorf(
				"secret %q is not text, which AWS stores here; base64-encode it first",
				alias,
			)
		}

		return providers.aws(store).Put(ctx, store.Name, string(value), create)
	}

	// A store of a plugin creates a secret that it does not have.
	if plugin := ref.Plugin; plugin != nil {
		store, err := providers.pluginStore(config, alias, plugin)

		if err != nil {
			return err
		}

		return store.Write(ctx, "", plugin.StoreName(alias), "", value)
	}

	if ref.Google == nil {
		return noSecretProvider(config, alias)
	}

	client := providers.google(config, ref.Google.Project)

	return client.Write(ctx, ref.Google.Name, value, create)
}

// DatabaseConnection describes how to reach the database with the given
// alias: at its client endpoint, which for a database with a local proxy is
// the published port on this computer, as the user of the database
// commands. Without credentials the password is left empty.
func (providers Providers) DatabaseConnection(
	ctx context.Context,
	config project.Effective,
	alias string,
	credentials bool,
) (database.Connection, error) {
	db, ok := config.Databases[alias]

	if !ok {
		return database.Connection{}, fmt.Errorf(
			"configure database target %q in %s",
			alias,
			config.Path,
		)
	}

	if err := localDatabase(config, alias, db); err != nil {
		return database.Connection{}, err
	}

	// The user of the database commands has the password settings of the
	// database, and without them those of its role, such as a manager
	// that Taito creates.
	passwordEnv, passwordSecret := db.PasswordEnv, db.PasswordSecret

	if passwordEnv == "" && passwordSecret == "" {
		role, _ := db.Role(db.ConnectionUser())
		passwordEnv, passwordSecret = role.Password()
	}

	// A plan, which reads no password, fails like the command would.
	if passwordSecret != "" && !credentials {
		if err := CheckSecret(config, passwordSecret); err != nil {
			return database.Connection{}, err
		}
	}

	host, port := db.ClientEndpoint()
	connection := database.Connection{
		Directory: config.Directory, Name: db.Name, Host: host, Port: strconv.Itoa(port),
		Credentials:        database.Credentials{User: db.ConnectionUser()},
		PasswordConfigured: passwordEnv != "" || passwordSecret != "",
		OptionFile:         db.Dialect == "mysql" && mysqlOptionFile(providers.lookupEnv),
	}

	if credentials {
		var err error

		if connection.Password, err = providers.password(
			ctx,
			config,
			alias,
			passwordEnv,
			passwordSecret,
		); err != nil {
			return database.Connection{}, err
		}
	}

	if db.MySQLTLS != nil {
		files, err := providers.tlsFiles(ctx, config, alias, *db.MySQLTLS)

		if err != nil {
			return database.Connection{}, err
		}

		connection.MySQLTLS = &database.MySQLTLS{
			CA:          files[0],
			Certificate: files[1],
			Key:         files[2],
		}
	}

	if tls := db.PostgresTLS; tls != nil {
		files, err := providers.tlsFiles(ctx, config, alias, tls.DatabaseTLS)

		if err != nil {
			return database.Connection{}, err
		}

		connection.Environment = []string{"PGSSLMODE=" + tls.Mode}

		if files[0] != "" {
			connection.Environment = append(connection.Environment, "PGSSLROOTCERT="+files[0])
		}

		if files[1] != "" {
			connection.Environment = append(
				connection.Environment,
				"PGSSLCERT="+files[1],
				"PGSSLKEY="+files[2],
			)
		}
	}

	return connection, nil
}

// tlsFiles returns the paths of the CA, the certificate and the key of
// tls, of the database with the given alias, in that order, or "" for one
// that tls leaves out. A path setting is a file of the project. A secret
// is read from its store and written to a file of SecretFiles, which the
// command removes when it ends; without SecretFiles, as in a plan, it is
// only checked, and its path is in SecretFilesPlaceholder.
func (providers Providers) tlsFiles(
	ctx context.Context,
	config project.Effective,
	alias string,
	tls project.DatabaseTLS,
) ([3]string, error) {
	var paths [3]string

	for index, file := range tls.Files() {
		// The environment is part of the name: a command may reach the
		// databases of two environments, as the cleanup of a worktree
		// does.
		name := fmt.Sprintf("%s-%s-%s.pem", config.Environment, alias, file.Setting)

		switch {
		case file.Path != "":
			paths[index] = filepath.Join(config.Directory, file.Path)
		case file.Secret != "" && providers.SecretFiles == nil:
			if err := CheckSecret(config, file.Secret); err != nil {
				return paths, err
			}

			paths[index] = filepath.Join(SecretFilesPlaceholder, name)
		case file.Secret != "":
			path, err := providers.SecretFiles.WriteOnce(name, func() ([]byte, error) {
				return providers.ReadSecret(ctx, config, file.Secret)
			})

			if err != nil {
				return paths, fmt.Errorf(
					"write the TLS %s of database target %q from secret %q: %w",
					file.Setting, alias, file.Secret, err,
				)
			}

			paths[index] = path
		}
	}

	return paths, nil
}

// mysqlOptionFile reports whether the MySQL client finds a password of its
// own; tests replace it.
var mysqlOptionFile = database.MySQLOptionFile

// DatabaseConnectionAs is DatabaseConnection as user, or as the user of
// the database commands when user is empty. A user other than that one
// connects with the password setting of the role in roles whose user it
// is, or without a password, which the client then asks for: the password
// settings of the database are those of its own user, who without them
// has those of its role too.
func (providers Providers) DatabaseConnectionAs(
	ctx context.Context,
	config project.Effective,
	alias, user string,
	credentials bool,
) (database.Connection, error) {
	db := config.Databases[alias]
	role, _ := db.Role(user)
	env, secretName := role.Password()
	// The user of the database commands has the password settings of the
	// database, and without them those of its role.
	own := user == "" || user == db.ConnectionUser() &&
		(db.PasswordEnv != "" || db.PasswordSecret != "" || env == "" && secretName == "")
	connection, err := providers.DatabaseConnection(ctx, config, alias, credentials && own)

	if err != nil || own {
		return connection, err
	}

	connection.Credentials = database.Credentials{User: user}
	connection.PasswordConfigured = env != "" || secretName != ""

	if !credentials {
		if secretName != "" {
			return connection, CheckSecret(config, secretName)
		}

		return connection, nil
	}

	connection.Password, err = providers.password(ctx, config, alias, env, secretName)

	return connection, err
}

// managedPasswordLength is the shortest password of a user that taito
// creates outside local, as Taito CLI (Bash) required of MySQL users. A local
// database takes any password.
const managedPasswordLength = 20

// password reads a password of the database with the given alias from the
// environment variable or the secret that holds it. Without either it is
// empty.
func (providers Providers) password(
	ctx context.Context,
	config project.Effective,
	alias, env, secretName string,
) (string, error) {
	switch {
	case env != "":
		password, ok := providers.lookupEnv(env)

		if !ok {
			return "", fmt.Errorf("database target %q requires environment variable %s", alias, env)
		}

		return password, nil
	case secretName != "":
		return providers.SecretVariable(ctx, config, secretName)
	}

	return "", nil
}

// rolePasswords tells which passwords of a database with managed users an
// operation reads, so that it works for whoever may read only those.
type rolePasswords struct {
	// admin is the user that creates the users, manager the manager, and
	// others the application and the viewer.
	admin, manager, others bool
}

// lifecyclePasswords returns the passwords that an operation of
// DatabaseLifecycle needs: all to create the users, and otherwise only
// that of the user it connects as.
func lifecyclePasswords(dialect, operation string) rolePasswords {
	switch {
	case operation == "create" || operation == "users":
		return rolePasswords{admin: true, manager: true, others: true}
	case operation == "exists" || operation == "drop-users" || dialect == "mysql":
		return rolePasswords{admin: true}
	default:
		return rolePasswords{manager: true}
	}
}

// databaseRoles returns how to create the users of the database with the
// given alias, and whether taito creates them: the manager has a password
// setting. With credentials it reads the passwords of needs, and without
// it only checks their secrets.
func (providers Providers) databaseRoles(
	ctx context.Context,
	config project.Effective,
	alias string,
	needs rolePasswords,
	credentials bool,
) (database.Roles, bool, error) {
	db, ok := config.Databases[alias]

	if !ok || !db.Roles.Manager.Managed() {
		return database.Roles{}, false, nil
	}

	// The master user creates the users in place of the user of the
	// database, whose password is then not needed.
	admin, err := providers.DatabaseConnection(
		ctx,
		config,
		alias,
		credentials && needs.admin && db.MasterUser == "",
	)

	if err != nil {
		return database.Roles{}, false, err
	}

	roles := database.Roles{
		Dialect:             db.Dialect,
		MaintenanceDatabase: db.MaintenanceDatabase,
	}

	if config.Environment != project.LocalEnvironment {
		roles.PasswordLength = managedPasswordLength
	}

	// A plan, which reads no password, fails like the command would.
	password := func(needed bool, env, secretName string) (string, error) {
		switch {
		case !needed:
			return "", nil
		case credentials:
			return providers.password(ctx, config, alias, env, secretName)
		case secretName != "":
			return "", CheckSecret(config, secretName)
		}

		return "", nil
	}

	if db.MasterUser != "" {
		admin.Credentials = database.Credentials{User: db.MasterUser}
		admin.PasswordConfigured = db.MasterPasswordEnv != "" || db.MasterPasswordSecret != ""

		if admin.Password, err = password(
			needs.admin,
			db.MasterPasswordEnv,
			db.MasterPasswordSecret,
		); err != nil {
			return database.Roles{}, false, err
		}
	}

	roles.Admin = admin

	for _, role := range []struct {
		settings    project.DatabaseRole
		credentials *database.Credentials
		needed      bool
	}{
		{db.Roles.Manager, &roles.Manager, needs.manager},
		{db.Roles.App, &roles.Application, needs.others},
		{db.Roles.Viewer, &roles.Viewer, needs.others},
	} {
		if !role.settings.Managed() {
			continue
		}

		role.credentials.User = role.settings.User

		if role.credentials.Password, err = password(
			role.needed,
			role.settings.PasswordEnv,
			role.settings.PasswordSecret,
		); err != nil {
			return database.Roles{}, false, err
		}
	}

	return roles, true, nil
}

// databaseGrants returns the privileges of the users that the roles of db
// name, whether taito creates them or not, which connection creates the
// database and grants with. created are the users that the command before
// creates.
func databaseGrants(
	db project.Database,
	connection database.Connection,
	created []string,
) database.Grants {
	grants := database.Grants{
		Dialect:             db.Dialect,
		MaintenanceDatabase: db.MaintenanceDatabase,
		Locale:              db.Locale,
		Connection:          connection,
		Master:              db.MasterUser,
		Manager:             db.Roles.Manager.User,
		Application:         db.Roles.App.User,
		Viewer:              db.Roles.Viewer.User,
		Restrict:            db.Roles.Manager.Managed(),
		Created:             created,
	}

	// Without a master user, the user of the database is the administrator
	// that creates the users.
	if grants.Restrict {
		grants.Master = cmp.Or(db.MasterUser, db.ConnectionUser())
		grants.Connect = []string{db.User, db.Roles.Default.User}
	}

	return grants
}

// DatabaseLifecycle returns the commands that create, drop or recreate the
// database with the given alias, or end its sessions, or with operation
// "users" create its users and grant their privileges, or with operation
// "exists" print 1 when the database exists, or with operation
// "drop-users" drop its managed users. Create and recreate grant the users
// of the roles their privileges, and end with the SQL file of initFile,
// when the database has one. For a database with managed users, create
// also creates the users, and the other operations run as the manager for
// PostgreSQL and as the administrator for MySQL. Otherwise they run as the
// LifecycleUser for PostgreSQL, and as the user of the other commands for
// MySQL, where only an administrator may create a database. Each operation
// reads only the passwords that it needs. Without credentials the commands
// are for a plan. A MySQL kill has two commands; see
// database.RunMySQLKill.
func (providers Providers) DatabaseLifecycle(
	ctx context.Context,
	config project.Effective,
	alias, operation string,
	credentials bool,
) ([]process.Command, error) {
	db := config.Databases[alias]
	roles, managed, err := providers.databaseRoles(
		ctx, config, alias, lifecyclePasswords(db.Dialect, operation), credentials,
	)

	if err != nil {
		return nil, err
	}

	if operation == "drop-users" {
		if !managed {
			return nil, fmt.Errorf(
				"database target %q has no users that Taito created; it drops those of roles when roles.manager has a passwordEnv or passwordSecret in %s",
				alias,
				config.Path,
			)
		}

		drop, err := roles.DropUsers()

		return []process.Command{drop}, err
	}

	connection, err := providers.lifecycleConnection(
		ctx, config, alias, operation, roles, managed, credentials,
	)

	if err != nil {
		return nil, err
	}

	var (
		steps   []process.Command
		created []string
	)

	if managed && (operation == "create" || operation == "users") {
		users, err := roles.Users(credentials)

		if err != nil {
			return nil, err
		}

		steps, created = append(steps, users), roles.Names()
	}

	grants := databaseGrants(db, connection, created)
	grant := operation == "create" || operation == "recreate" || operation == "users"

	switch {
	case operation == "users" && !managed && grants.Empty():
		return nil, fmt.Errorf(
			"database target %q has no users to create or to grant privileges to; name them in roles, and give roles.manager a passwordEnv or passwordSecret for Taito to create them, in %s",
			alias,
			config.Path,
		)
	case grant && (managed || !grants.Empty()):
		command, err := grants.Command(operation)

		if err != nil {
			return nil, err
		}

		steps = append(steps, command)
	default:
		if steps, err = (database.Lifecycle{
			Dialect:             db.Dialect,
			Operation:           operation,
			MaintenanceDatabase: db.MaintenanceDatabase,
			Locale:              db.Locale,
		}).Commands(connection); err != nil {
			return nil, err
		}
	}

	if db.InitFile == "" || operation != "create" && operation != "recreate" {
		return steps, nil
	}

	// The SQL file of initFile runs in a new database as the user that
	// created it, so that what it creates has the privileges of the roles.
	request, err := database.Parse(
		[]string{db.Dialect, "import", filepath.Join(config.Directory, db.InitFile)},
	)

	if err != nil {
		return nil, err
	}

	step := request.Command(connection)

	// The MySQL client reads the file on stdin, as database import gives
	// it.
	if db.Dialect == "mysql" {
		step.Stdin = &lazyFile{path: request.File}
	}

	return append(steps, step), nil
}

// lifecycleConnection returns the connection that an operation of
// DatabaseLifecycle runs with. With managed users, the manager runs what
// the user of the database otherwise does. The password settings of the
// database are those of its user, so another user, such as an unmanaged
// manager, connects with the connect password of its role, or the client
// asks for the password, or psql reads PGPASSWORD.
func (providers Providers) lifecycleConnection(
	ctx context.Context,
	config project.Effective,
	alias, operation string,
	roles database.Roles,
	managed, credentials bool,
) (database.Connection, error) {
	db := config.Databases[alias]

	if !managed {
		user := db.ConnectionUser()

		if db.Dialect == "postgres" {
			user = db.LifecycleUser(config.Environment)
		}

		return providers.DatabaseConnectionAs(ctx, config, alias, user, credentials)
	}

	// In MySQL only an administrator may create a database and grant. For
	// PostgreSQL the administrator, who can connect before the manager is
	// created, is asked whether the database exists, and the manager owns
	// it.
	connection := roles.Admin

	if db.Dialect == "postgres" && operation != "exists" {
		connection.Credentials = roles.Manager
		connection.PasswordConfigured = true
	}

	return connection, nil
}

// DatabaseProxy returns the command that forwards the database with the
// given alias to port on the loopback address, and the output line that
// marks it as ready, or "" for a proxy that is ready once its port accepts
// connections.
func (providers Providers) DatabaseProxy(
	ctx context.Context,
	config project.Effective,
	alias, port string,
) (process.Command, string, error) {
	db, ok := config.Databases[alias]

	if !ok || db.Proxy == nil || db.Proxy.Local != nil {
		return process.Command{}, "", fmt.Errorf(
			"configure a proxy for database target %q in %s",
			alias,
			config.Path,
		)
	}

	if err := localDatabase(config, alias, db); err != nil {
		return process.Command{}, "", err
	}

	if cloud := db.Proxy.CloudSQL; cloud != nil {
		proxy := database.CloudSQLProxy{
			Project: cloud.Project, Region: cloud.Region, Instance: cloud.Instance,
			Port: port, Address: database.LoopbackAddress, Directory: config.Directory,
		}

		if cloud.CredentialsFile != "" {
			proxy.CredentialsFile = filepath.Join(config.Directory, cloud.CredentialsFile)
		}

		cmd, err := proxy.Command()

		return cmd, database.CloudSQLReadyMessage, err
	}

	// ssh prints nothing once the tunnel works: the port tells.
	if tunnel := db.Proxy.SSH; tunnel != nil {
		cmd, err := database.SSHTunnel{
			Server: tunnel.Server, Address: database.LoopbackAddress, Port: port,
			Host: db.Host, HostPort: db.TCPPort(), Directory: config.Directory,
		}.Command()

		return cmd, "", err
	}

	scope, workload, mapping, err := providers.kubernetesProxy(config, db, port)

	if err != nil {
		return process.Command{}, "", err
	}

	cmd, err := scope.PortForwardCommand(ctx, workload, mapping, database.LoopbackAddress)

	return cmd, "Forwarding from ", err
}

// KubernetesProxyPlan returns the commands of a Kubernetes database proxy
// for a plan: the pod lookup, and the port-forward with kube.PodPlaceholder
// for the pod. It runs nothing.
func (providers Providers) KubernetesProxyPlan(
	config project.Effective,
	alias, port string,
) ([]process.Command, error) {
	db, ok := config.Databases[alias]

	if !ok || db.Proxy == nil || db.Proxy.Kubernetes == nil {
		return nil, fmt.Errorf(
			"configure a Kubernetes proxy for database target %q in %s",
			alias,
			config.Path,
		)
	}

	if err := localDatabase(config, alias, db); err != nil {
		return nil, err
	}

	scope, workload, mapping, err := providers.kubernetesProxy(config, db, port)

	if err != nil {
		return nil, err
	}

	return scope.PortForwardPlan(workload, mapping, database.LoopbackAddress), nil
}

// kubernetesProxy returns the scope, pod target and port mapping of the
// Kubernetes proxy of db.
func (providers Providers) kubernetesProxy(
	config project.Effective,
	db project.Database,
	port string,
) (kube.Scope, kube.Target, string, error) {
	settings := db.Proxy.Kubernetes
	scope, err := providers.Kubernetes(config)

	if err != nil {
		return kube.Scope{}, kube.Target{}, "", err
	}

	target, err := config.Kubernetes.Target(settings.Target)

	if err != nil {
		return kube.Scope{}, kube.Target{}, "", err
	}

	// A proxy in another namespace is no workload of the project: the
	// selector of the project does not select it.
	if settings.Namespace != "" && settings.Namespace != scope.Namespace {
		scope.Namespace = settings.Namespace
		target = config.Kubernetes.Targets[settings.Target]
		target.Selector = strings.TrimSpace(target.Selector)
	}

	workload := kube.Target{
		Name:      settings.Target,
		Selector:  target.Selector,
		Container: target.Container,
	}

	return scope, workload, port + ":" + strconv.Itoa(settings.Port), nil
}

// lazyFile reads a file that it opens at the first read, so that a
// command that never runs opens nothing.
type lazyFile struct {
	path string
	file *os.File
}

func (lazy *lazyFile) Read(buffer []byte) (int, error) {
	if lazy.file == nil {
		file, err := os.Open(lazy.path)

		if err != nil {
			return 0, fmt.Errorf("open the SQL file of initFile: %w", err)
		}

		lazy.file = file
	}

	count, err := lazy.file.Read(buffer)

	if err != nil {
		_ = lazy.file.Close()
	}

	return count, err
}
