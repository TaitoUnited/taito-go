package project

import (
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// The names that project files read change with the migration: the
// settings of the Bash version that Taito provides become TAITO_* values,
// and the others become variables of the variables section, without the
// taito_ prefix, which is reserved.

// runtimeNames are the settings that the Bash version set while a command
// ran, which taito-config.sh does not set, with the TAITO_* value that
// stands for each.
var runtimeNames = map[string]string{
	"taito_build_image_tag": TaitoImageTag,
	"taito_target_image":    TaitoImageTag,
}

// bashState are the settings of the Bash version that describe a running
// command and have no value in the Go version. A project file that reads
// one goes on the checklist.
var commandState = map[string]string{
	"taito_options": "the options of the running command; leave it out, " +
		"as a command that a task runs does not repeat the options of its caller",
	"taito_command":         "the name of the running command; a task knows its own name",
	"taito_target":          "the target of the running command; a task gets the target as its first argument",
	"taito_skip_override":   "the -z option, which the Go version does not have",
	"taito_command_context": "the command that started the running one, which the Go version does not tell",
	"taito_vout":            "where verbose output goes; print to stderr",
	"taito_dout":            "where debug output goes; print to stderr",
	"taito_verbose":         "set by --verbose; read your own variable instead",
	"taito_debug":           "set by --debug; read your own variable instead",
	"taito_branch": "the Git branch of the environment, which the Bash version worked out " +
		"from the name of the environment",
	"taito_host_user": "the user and group ids of the developer, which the launcher of the Bash " +
		"version exported; export your own variable in the shell, or use a fixed id such as 1000",
	"taito_host_user_uid": "the user id of the developer, which the launcher of the Bash version " +
		"exported; read a variable of your own with a default, such as ${HOST_UID:-1000}, and " +
		"export HOST_UID in the shell where the id matters (Linux)",
	"taito_host_user_gid": "the group id of the developer, which the launcher of the Bash version " +
		"exported; read a variable of your own with a default, such as ${HOST_GID:-1000}",
	"taito_host_os":    "the operating system of the developer; run uname in the script",
	"taito_host_uname": "the operating system of the developer; run uname in the script",
	"taito_mode":       "ci in the CI/CD images of the Bash version; read CI, which CI systems set to true",
}

// BashBranch returns the taito_branch that the Bash version set for an
// environment, by its taito_env: the name of the environment, master for
// prod, and nothing for local.
func BashBranch(taitoEnv string) string {
	switch taitoEnv {
	case "prod":
		return "master"
	case LocalEnvironment:
		return ""
	}

	return taitoEnv
}

// CommandState tells whether the Bash version set name only while a
// command ran, so that taito-config.sh has no value for it.
func CommandState(name string) bool { return commandState[name] != "" }

// renames are the new names of the settings that project files read.
type renames struct {
	// to is the new name of a setting, by its name in the Bash version.
	to map[string]string
	// from is the reverse of to. Two settings may share a TAITO_* value,
	// such as taito_env and taito_target_env; then from names the first.
	from map[string]string
	// problems are the settings that cannot be renamed, with the reason.
	problems map[string]string
}

// provided tells whether name is a value that Taito provides.
func provided(name string) bool { return strings.HasPrefix(name, TaitoPrefix) }

// renamed returns the name that project files read setting by after the
// migration: a TAITO_* value, or the variable.
func (names renames) renamed(setting string) string {
	if name, found := names.to[setting]; found {
		return name
	}

	return variableName(setting)
}

// variableName is the name of the variable of a setting: the setting
// without the taito_ prefix.
func variableName(setting string) string {
	if name, found := strings.CutPrefix(setting, "taito_"); found && name != "" {
		return name
	}

	return setting
}

var databaseSetting = regexp.MustCompile(`^db_(.+)_(host|port|name|username)$`)

// planNames decides the TAITO_* values that stand for settings. A setting
// maps to a value only when the value is the same as the setting in every
// environment and sample of settings, so that a file reads what it read:
// taito_env maps to TAITO_ENV unless the Bash version runs some
// environment with the settings of another, such as pr-123 as dev. others
// are the environment names of the other evaluated samples, such as those
// of a pattern that the migration could not write, by sample: they decide
// only taito_env and taito_target_env, as the environments of a lost
// pattern still read the files.
func planNames(settings, others map[string]map[string]string) renames {
	names := renames{
		to:       map[string]string{},
		from:     map[string]string{},
		problems: map[string]string{},
	}
	everywhere := func(equal func(environment string, variables map[string]string) bool) bool {
		for environment, variables := range settings {
			if !equal(environment, variables) {
				return false
			}
		}

		return len(settings) > 0
	}

	maps.Copy(names.to, runtimeNames)

	for _, name := range []string{"taito_env", "taito_target_env"} {
		same := func(environment string, variables map[string]string) bool {
			value, set := variables[name]
			return !set || value == environment
		}

		if everywhere(same) && !slices.ContainsFunc(
			slices.Collect(maps.Keys(others)),
			func(environment string) bool { return !same(environment, others[environment]) },
		) {
			names.to[name] = TaitoEnv
		}
	}

	project := ""

	if everywhere(func(_ string, variables map[string]string) bool {
		if project == "" {
			project = variables["taito_project"]
		}

		return ValidName(variables["taito_project"]) && variables["taito_project"] == project
	}) {
		names.to["taito_project"] = TaitoProject
	}

	// The values of a database are those of the section that the
	// migration writes from the same settings.
	candidates := map[string]bool{}

	for _, variables := range settings {
		for name := range variables {
			if databaseSetting.MatchString(name) {
				candidates[name] = true
			}
		}
	}

	suffixes := map[string]string{
		"host":     "_HOST",
		"port":     "_PORT",
		"name":     "_NAME",
		"username": "_USER",
	}

	for name := range candidates {
		match := databaseSetting.FindStringSubmatch(name)
		alias, field := match[1], match[2]

		if everywhere(func(_ string, variables map[string]string) bool {
			if !slices.Contains(strings.Fields(variables["taito_databases"]), alias) {
				return false
			}

			database, problem := databaseSection(alias, variables)

			if problem != "" {
				return false
			}

			value := map[string]string{
				"host": database.Host, "port": strconv.Itoa(database.TCPPort()),
				"name": database.Name, "username": database.ConnectionUser(),
			}[field]

			return variables[name] == value
		}) {
			names.to[name] = taitoDatabasePrefix + TaitoDatabaseSegment(alias) + suffixes[field]
		}
	}

	for _, setting := range slices.Sorted(maps.Keys(names.to)) {
		if _, taken := names.from[names.to[setting]]; !taken {
			names.from[names.to[setting]] = setting
		}
	}

	return names
}

// variable returns the variable of a setting that is not a TAITO_* value,
// or why it cannot be one. taken are the settings of the project, by name:
// a variable must not take the name of another setting.
func (names *renames) variable(setting string, taken func(string) bool) (string, bool) {
	name := names.renamed(setting)

	switch problem := VariableNameProblem(name); {
	case provided(name):
		return name, false
	case problem != "":
		names.problems[setting] = problem
		return "", false
	case name != setting && taken(name):
		names.problems[setting] = "the project also has a setting named " + name
		return "", false
	}

	if _, taken := names.from[name]; !taken {
		names.from[name] = setting
	}

	return name, true
}

// OldName returns the setting of the Bash version that a name of a
// migrated project file stands for, given the settings that exist: a
// TAITO_* value by the fixed mapping, and a variable by its own name or
// with the taito_ prefix.
func OldName(name string, settings map[string]string) string {
	switch {
	case name == TaitoProject:
		return "taito_project"
	case name == TaitoEnv:
		return "taito_target_env"
	case name == TaitoNamespace:
		return "taito_namespace"
	case name == TaitoImageTag:
		return "taito_build_image_tag"
	case strings.HasPrefix(name, taitoDatabasePrefix):
		rest := strings.TrimPrefix(name, taitoDatabasePrefix)

		for suffix, field := range map[string]string{
			"_HOST": "host", "_PORT": "port", "_NAME": "name", "_USER": "username",
		} {
			segment, found := strings.CutSuffix(rest, suffix)

			if !found {
				continue
			}

			for _, alias := range strings.Fields(settings["taito_databases"]) {
				if TaitoDatabaseSegment(alias) == segment {
					return "db_" + alias + "_" + field
				}
			}
		}
	}

	if _, found := settings[name]; found {
		return name
	}

	if _, found := settings["taito_"+name]; found {
		return "taito_" + name
	}

	return name
}
