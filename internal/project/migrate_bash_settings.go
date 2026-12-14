package project

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/cliname"
)

// errLegacySection is the error of the legacy section, which gave the
// commands of the Bash version of Taito CLI their settings. This version
// runs no Bash commands, so a taito.yaml cannot have the section.
var errLegacySection = errors.New(
	"the legacy section is not supported: it held the settings of the Bash version of " +
		"Taito CLI, whose commands this version does not run. Remove the section, or in a " +
		"project that still has its taito-config.sh, write taito.yaml again with '" +
		cliname.Command + " config migrate --write --force'",
)

// bashSettings are the settings of taito-config.sh in a draft of config
// migrate, which checks its conversion by comparing what the draft stands
// for with what taito-config.sh exports. A taito.yaml cannot have them.
type bashSettings struct {
	// Project is the project name, taito_project of the Bash runtime.
	Project string `yaml:"project,omitempty" schema:"pattern=name"`
	// Organization is the organization of the project, taito_organization
	// of the Bash runtime.
	Organization string `yaml:"organization,omitempty"`
	// Environment is taito_env of the Bash runtime when it differs from the
	// name of the environment, such as `dev` for PR environments that
	// share the resources of dev, as 1.x projects set up in
	// taito-config.sh. taito_target_env stays the name given with --env.
	Environment string `yaml:"environment,omitempty" schema:"pattern=name" default:"the name of the environment"`
	// Plugins lists the Bash plugins of the project in the order that they
	// run, such as `docker` or `gcp-db:-local`.
	Plugins []string `yaml:"plugins,omitempty" schema:"items=legacyPlugin"`
	// Variables are other settings of the Bash runtime and its plugins, such
	// as `taito_vc_repository`, by variable name.
	Variables map[string]string `yaml:"variables,omitempty" schema:"keys=legacyVariable"`
}

var legacySetting = regexp.MustCompile(`^[a-z][a-z0-9_]*_[a-zA-Z0-9_]+$`)
var legacyPlugin = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_./~#@:-]*$`)

func (settings *bashSettings) validate() error {
	if settings == nil {
		return nil
	}

	var problems []error

	if settings.Project != "" && !ValidName(settings.Project) {
		problems = append(problems, entry(errors.New("invalid project name"), "legacy", "project"))
	}

	if settings.Environment != "" && !ValidName(settings.Environment) {
		problem := fmt.Errorf("invalid environment name %q", settings.Environment)
		problems = append(problems, entry(problem, "legacy", "environment"))
	}

	for _, plugin := range settings.Plugins {
		if !legacyPlugin.MatchString(plugin) {
			problems = append(
				problems,
				entry(fmt.Errorf("invalid legacy plugin %q", plugin), "legacy", "plugins"),
			)
		}
	}

	for _, name := range slices.Sorted(maps.Keys(settings.Variables)) {
		if !LegacyVariable(name) || strings.ContainsRune(settings.Variables[name], 0) {
			problem := fmt.Errorf("unsupported legacy variable %q", name)
			problems = append(problems, entry(problem, "legacy", "variables", name))
		}
	}

	return errors.Join(problems...)
}

// LegacyVariable recognizes config settings, excluding invocation state.
func LegacyVariable(name string) bool {
	if !legacySetting.MatchString(name) || strings.HasPrefix(name, "taito_go_") {
		return false
	}

	switch name {
	case "taito_project", "taito_organization", "taito_plugins", "taito_version",
		"taito_env", "taito_target_env", "taito_target", "taito_dest_env", "taito_mode",
		"taito_command", "taito_orig_command", "taito_command_root_context", "taito_project_path",
		"taito_cli_path", "taito_src_path", "taito_lib_path", "taito_util_path",
		"taito_plugin_path", "taito_plugins_path", "taito_options":
		return false
	default:
		return true
	}
}

// ProjectName returns the name of the project.
func (config Effective) ProjectName() string { return config.Name }

// bashVariables returns the settings of the Bash version that the
// configuration stands for: the variables of a draft, then the settings of
// the typed sections, which take precedence. environments are the
// environments of taito.yaml.
func (config Effective) bashVariables(environments []string) (map[string]string, error) {
	settings := cmp.Or(config.bash, &bashSettings{})
	variables := make(map[string]string, len(settings.Variables))
	maps.Copy(variables, settings.Variables)
	variables["taito_version"] = strconv.Itoa(config.Version)
	variables["taito_plugins"] = strings.Join(settings.Plugins, " ")

	// A project that sets name but not legacy.project still tells the
	// runtime its name.
	if project := cmp.Or(settings.Project, config.Name); project != "" {
		variables["taito_project"] = project
	}

	if settings.Organization != "" {
		variables["taito_organization"] = settings.Organization
	}

	if settings.Environment != "" {
		variables["taito_env"] = settings.Environment
	}

	// legacy.variables keeps the order of taito_environments, and leaves
	// out local, when it differs from the environments of taito.yaml.
	if _, set := variables["taito_environments"]; !set && len(environments) > 0 {
		variables["taito_environments"] = strings.Join(environments, " ")
	}

	if config.Kubernetes != nil {
		variables["taito_namespace"] = config.Kubernetes.Namespace
		variables["TAITO_GO_KUBE_CONTEXT"] = config.Kubernetes.Context
		variables["TAITO_GO_KUBE_NAMESPACE"] = config.Kubernetes.Namespace
	}

	maps.Copy(variables, config.ZoneVariables())

	if config.CloudRun != nil {
		variables["taito_zone"] = config.CloudRun.Project
		variables["taito_resource_namespace_id"] = config.CloudRun.Project
		variables["taito_provider_region"] = config.CloudRun.Region

		// The gcp-run plugin uses the same services as taito-go cloud-run.
		for alias, service := range config.CloudRun.Targets {
			variables[CloudRunServiceVariable(alias)] = service
		}
	}

	// Validation rejects an alias that no db_ALIAS_ setting can name when
	// taito.yaml has a legacy section. Without one the 1.x commands still
	// get the databases whose aliases they can name.
	databases := slices.DeleteFunc(
		slices.Sorted(maps.Keys(config.Databases)),
		func(alias string) bool { return !legacyDatabaseAlias(alias) },
	)

	for _, alias := range databases {
		for name, value := range config.Databases[alias].legacySettings() {
			variables["db_"+alias+"_"+name] = value
		}
	}

	if len(databases) > 0 {
		variables["taito_databases"] = strings.Join(databases, " ")
	}

	if len(config.Links) > 0 {
		variables["link_urls"] = linkURLs(config.Links)
	}

	for name, value := range variables {
		if strings.ContainsRune(value, 0) {
			return nil, fmt.Errorf("legacy variable %s contains a NUL byte", name)
		}
	}

	return variables, nil
}

// legacyDatabaseAlias reports whether the db_ALIAS_ settings of the Bash
// runtime can name the database alias: Bash variable names have no - or .
// in them.
func legacyDatabaseAlias(alias string) bool {
	return LegacyVariable("db_" + alias + "_name")
}

// validateLegacyDatabases rejects, with a legacy section, the database
// aliases that the Bash runtime cannot name.
func (data config) validateLegacyDatabases() error {
	if data.Bash == nil {
		return nil
	}

	var problems []error

	for _, alias := range slices.Sorted(maps.Keys(data.Databases)) {
		if ValidName(alias) && !legacyDatabaseAlias(alias) {
			problems = append(
				problems,
				entry(fmt.Errorf("database alias %q cannot contain - or . with a legacy section: "+
					"the Bash runtime names its settings db_ALIAS_*", alias), "databases", alias),
			)
		}
	}

	return errors.Join(problems...)
}

// CloudRunServiceVariable names the setting that overrides the Cloud Run
// service of target for the gcp-run plugin. taito.yaml sets it from
// cloudRun.targets.
func CloudRunServiceVariable(target string) string {
	return "gcp_run_service_" + strings.NewReplacer("-", "_", ".", "_").Replace(target)
}

// databaseText and databaseFlags are the optional db_ALIAS_ settings of a
// database, by their name after the prefix, which the settings export only
// when they are set.
var (
	databaseText = map[string]func(*Database) *string{
		"instance":             func(db *Database) *string { return &db.Instance },
		"real_host":            func(db *Database) *string { return &db.RealHost },
		"master_username":      func(db *Database) *string { return &db.MasterUser },
		"master_password_hint": func(db *Database) *string { return &db.MasterPasswordHint },
		"username_suffix":      func(db *Database) *string { return &db.UserSuffix },
		"username":             func(db *Database) *string { return &db.User },
		"app_username":         func(db *Database) *string { return &db.Roles.App.User },
		"app_secret":           func(db *Database) *string { return &db.Roles.App.Secret },
		"app_user_suffix":      func(db *Database) *string { return &db.Roles.App.Suffix },
		"mgr_username":         func(db *Database) *string { return &db.Roles.Manager.User },
		"mgr_secret":           func(db *Database) *string { return &db.Roles.Manager.Secret },
		"mgr_user_suffix":      func(db *Database) *string { return &db.Roles.Manager.Suffix },
		"viewer_username":      func(db *Database) *string { return &db.Roles.Viewer.User },
		"viewer_secret":        func(db *Database) *string { return &db.Roles.Viewer.Secret },
		"viewer_user_suffix":   func(db *Database) *string { return &db.Roles.Viewer.Suffix },
		"default_secret":       func(db *Database) *string { return &db.Roles.Default.Secret },
		"default_user_suffix":  func(db *Database) *string { return &db.Roles.Default.Suffix },
	}
	databaseFlags = map[string]func(*Database) **bool{
		"create":                  func(db *Database) **bool { return &db.Create },
		"ssl_enabled":             func(db *Database) **bool { return &db.SSL.Enabled },
		"proxy_ssl_enabled":       func(db *Database) **bool { return &db.SSL.Proxy },
		"ssl_client_cert_enabled": func(db *Database) **bool { return &db.SSL.ClientCert },
		"ssl_server_cert_enabled": func(db *Database) **bool { return &db.SSL.ServerCert },
	}
)

// legacySettings returns the db_ALIAS_ settings of the database by their
// name after the prefix. The default user is user unless the default role
// names one.
func (db Database) legacySettings() map[string]string {
	dialect := db.Dialect

	if dialect == "postgres" {
		dialect = "pg"
	}

	settings := map[string]string{
		"type": dialect,
		"host": db.Host,
		"port": strconv.Itoa(db.TCPPort()),
		"name": db.Name,
	}

	if user := cmp.Or(db.Roles.Default.User, db.User); user != "" {
		settings["default_username"] = user
	}

	if db.RealPort != 0 {
		settings["real_port"] = strconv.Itoa(db.RealPort)
	}

	if db.Proxy != nil && db.Proxy.Local != nil && db.Proxy.Local.Port != 0 {
		settings["external_port"] = strconv.Itoa(db.Proxy.Local.Port)
	}

	for name, field := range databaseText {
		if value := *field(&db); value != "" {
			settings[name] = value
		}
	}

	for name, field := range databaseFlags {
		if value := *field(&db); value != nil {
			settings[name] = strconv.FormatBool(*value)
		}
	}

	return settings
}
