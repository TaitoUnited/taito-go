package bridge

import (
	"cmp"
	"strconv"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/database"
)

// The database settings of the steps: the connection, credentials and TLS
// files of the database of the target, from the db_TARGET_* settings and
// the fetched secrets.

// databaseConnection connects the client of request to the database, as the
// user that databaseCredentials picks.
func (step nativeStep) databaseConnection(request database.Request) database.Connection {
	name := step.getenv("database_name")
	fallback := name + "_app"

	if request.Dialect == "mysql" {
		fallback = name + "a"
	}

	return step.secureDatabase(database.Connection{
		Name: name, Host: step.getenv("database_host"), Port: step.getenv("database_port"),
		Credentials: databaseCredentials(step.getenv, request, fallback),
	}, request.Dialect == "mysql")
}

// databaseCredentials picks the user of a database client: an explicit username without
// a password, or the first configured user with a password.
func databaseCredentials(
	getenv func(string) string,
	request database.Request,
	fallbackUser string,
) database.Credentials {
	if request.Username != "" {
		return database.Credentials{User: request.Username}
	}

	defaultPassword := getenv("taito_default_password")
	fallback := database.Credentials{
		User:     cmp.Or(getenv("database_username"), fallbackUser),
		Password: cmp.Or(getenv("database_password"), defaultPassword),
	}
	mysqlDump := request.Dialect == "mysql" && request.Operation == "dump"

	if mysqlDump && getenv("taito_env") == "local" {
		return fallback
	}

	preferred := database.Credentials{
		User:     getenv("database_default_username"),
		Password: getenv("database_default_password"),
	}
	build := database.Credentials{
		User:     getenv("database_build_username"),
		Password: getenv("database_build_password"),
	}
	app := database.Credentials{
		User:     getenv("database_app_username"),
		Password: getenv("database_app_password"),
	}

	switch {
	case preferred.User != "" && preferred.Password != "":
		return preferred
	case build.User != "" && build.Password != "":
		return build
	case app.User != "" && app.Password != "" && fallback.Password == defaultPassword:
		return app
	case build.User != "" && !mysqlDump:
		return build
	default:
		return fallback
	}
}

// secureDatabase adds the TLS settings of the database to connection: the
// PGSSL* variables for PostgreSQL, the client certificates for MySQL.
func (step nativeStep) secureDatabase(
	connection database.Connection,
	mysql bool,
) database.Connection {
	if mysql {
		connection.MySQLTLS = step.mysqlTLS()
	} else {
		connection.Environment = step.postgresSSL()
	}

	return connection
}

// databaseSSL returns the TLS setting, true or false, of the direct or the
// proxied connection that the command uses, or "" when it is not set.
// Connections use TLS unless it is false.
func (step nativeStep) databaseSSL() string {
	switch step.getenv("taito_command_requires_db_proxy") {
	case "false":
		return step.getenv("database_ssl_enabled")
	case "true":
		return step.getenv("database_proxy_ssl_enabled")
	}

	return ""
}

// databaseSSLFiles returns the client certificate files of the database
// instance.
func (step nativeStep) databaseSSLFiles() (ca, cert, key string) {
	file := func(kind string) string {
		value, _ := secretByName(step.getenv, step.getenv("database_instance")+"-db-ssl."+kind)
		return strings.TrimPrefix(value, "secret_file:")
	}

	return file("ca"), file("cert"), file("key")
}

// postgresSSL returns the PGSSL* variables of the connection.
func (step nativeStep) postgresSSL() []string {
	variables := []string{"PGSSLMODE=prefer"}

	if step.getenv("taito_env") != "local" && step.databaseSSL() != "false" {
		ca, cert, key := step.databaseSSLFiles()
		variables = []string{
			"PGSSLMODE=require",
			"PGSSLROOTCERT=" + ca,
			"PGSSLCERT=" + cert,
			"PGSSLKEY=" + key,
		}
	}

	// Kept from plugins/postgres-db/lib/exec.bash, marked "TODO: remove": the
	// databases of the legacy gcloud-temp1 zone do not require TLS. Remove
	// this once no project uses that zone.
	if step.getenv("taito_zone") == "gcloud-temp1" {
		variables[0] = "PGSSLMODE=prefer"
	}

	return variables
}

// mysqlTLS returns the TLS of a MySQL connection: nil without TLS, the
// PREFERRED mode locally like PGSSLMODE=prefer unless TLS is enabled
// explicitly, and otherwise the client certificates.
func (step nativeStep) mysqlTLS() *database.MySQLTLS {
	switch ssl := step.databaseSSL(); {
	case ssl == "false":
		return nil
	case ssl != "true" && step.getenv("taito_env") == "local":
		return &database.MySQLTLS{Mode: "PREFERRED"}
	}

	ca, cert, key := step.databaseSSLFiles()

	return &database.MySQLTLS{CA: ca, Certificate: cert, Key: key}
}

// secretByName returns the value of the configured secret name and whether
// it changed, like taito::expose_secret_by_name.
func secretByName(getenv func(string) string, name string) (string, bool) {
	for _, s := range chainSecrets(getenv) {
		if s.name == name {
			return s.value, s.changed
		}
	}

	return "", false
}

// withValues returns step with values in front of its variables, like the
// shell variables that a Bash helper sets for the rest of a handler.
func (step nativeStep) withValues(values map[string]string) nativeStep {
	getenv, lookup := step.getenv, step.lookupenv
	step.lookup = func(name string) (string, bool) {
		if value, ok := values[name]; ok {
			return value, true
		}

		return lookup(name)
	}
	step.getenv = func(name string) string {
		if value, ok := values[name]; ok {
			return value
		}

		return getenv(name)
	}

	return step
}

// exposeDatabaseUsers returns step with the users and passwords of the
// database from its secrets, like taito::expose_db_user_credentials:
// database_ROLE_username, database_ROLE_password and
// database_ROLE_password_changed for the app, build (manager), viewer and
// default roles.
func (step nativeStep) exposeDatabaseUsers() nativeStep {
	getenv := step.getenv
	values := map[string]string{}
	expose := func(role, user, secret string) {
		password, changed := secretByName(getenv, secret)
		values["database_"+role+"_username"] = user
		values["database_"+role+"_password"] = password
		values["database_"+role+"_password_changed"] = ""

		if changed {
			values["database_"+role+"_password_changed"] = "true"
		}
	}
	appUser, appSecret := databaseAppUser(getenv)
	managerUser, managerSecret := databaseManagerUser(getenv)

	expose("app", appUser, appSecret)
	expose("build", managerUser, managerSecret)

	for _, role := range []string{"viewer", "default"} {
		if user, secret := getenv(
			"database_"+role+"_username",
		), getenv(
			"database_"+role+"_secret",
		); user != "" &&
			secret != "" {
			expose(role, user, secret)
		}
	}

	if getenv("taito_target_env") != "local" && getenv("taito_quiet") != "true" &&
		values["database_app_password"] == "" && values["database_build_password"] == "" &&
		values["database_viewer_password"] == "" && values["database_default_password"] == "" {
		step.eprintln(
			step.noted(
				"WARNING: Failed to determine database passwords. If you have not been",
				"authenticated, run '"+commandName()+" auth:"+getenv(
					"taito_target_env",
				)+"' and try again.",
			)...)
	}

	return step.withValues(values)
}

// databaseAppUser returns the application user of the database settings
// and the secret of its password, like taito::expose_db_user_credentials.
func databaseAppUser(getenv func(string) string) (string, string) {
	name := getenv("database_name")
	secret := "db." + name + ".app"

	if version, _ := strconv.Atoi(getenv("taito_version")); version >= 1 {
		secret = cmp.Or(getenv("database_app_secret"), name+"-db-app.password")
	}

	return cmp.Or(getenv("database_app_username"), name+"_app"), secret
}

// databaseManagerUser returns the manager user of the database settings,
// which the build role of taito::expose_db_user_credentials uses, and the
// secret of its password.
func databaseManagerUser(getenv func(string) string) (string, string) {
	name := getenv("database_name")
	secret := "db." + name + ".build"

	if version, _ := strconv.Atoi(getenv("taito_version")); version >= 1 {
		secret = cmp.Or(getenv("database_mgr_secret"), name+"-db-mgr.password")
	}

	return cmp.Or(getenv("database_mgr_username"), name), secret
}

// forDatabase returns step for database target, with the database_*
// settings of the target like taito::export_database_config.
func (step nativeStep) forDatabase(target string) nativeStep {
	values := map[string]string{"taito_target": target}

	if step.getenv("db_"+target+"_name") != "" {
		for _, name := range []string{
			"create", "instance", "type", "name", "collate", "template", "username_suffix", "host", "real_host",
			"real_port", "proxy_host", "proxy_port", "port", "external_port", "ssl_enabled", "proxy_ssl_enabled",
			"master_username", "master_password_hint", "master_database", "app_username", "app_secret",
			"mgr_username", "mgr_secret", "viewer_username", "viewer_secret", "default_username", "default_secret",
			"username", "username_internal", "password", "build_username", "build_username_internal",
		} {
			values["database_"+name] = step.databaseSetting(target, name)
		}

		for _, role := range []string{"master", "app", "mgr", "viewer", "default"} {
			values["database_"+role+"_username_internal"] = internalUser(
				values["database_"+role+"_username"],
			)
		}

		for _, user := range []string{"username", "build_username"} {
			values["database_"+user+"_internal"] = cmp.Or(
				values["database_"+user+"_internal"],
				values["database_"+user],
			)
		}

		if step.getenv("taito_command_requires_database") == "true" &&
			step.getenv("taito_command_requires_db_proxy") == "false" {
			values["database_host"] = cmp.Or(values["database_real_host"], values["database_host"])
			values["database_port"] = cmp.Or(values["database_real_port"], values["database_port"])
		}
	}

	return step.withValues(values)
}

// internalUser drops the server from a user such as user@server, which
// Azure uses, like ${user%@*}.
func internalUser(user string) string {
	if at := strings.LastIndex(user, "@"); at >= 0 {
		return user[:at]
	}

	return user
}
