package extension

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Manifest is a taito-plugin.yaml file. Version 1 declares tasks only;
// version 2 also adds commands, workflow steps, hooks and providers. Tasks
// are read by the project package, which validates them with the rest of
// the project configuration.
type Manifest struct {
	// Version is the manifest format: 1 declares tasks only, 2 also
	// commands, steps, hooks, providers and settings.
	Version int `yaml:"version" schema:"required,enum=1|2"`
	// Name is the plugin name. It qualifies the tasks of the plugin, as in
	// `NAME.TASK`, and selects the plugin in `environments.ENV.plugins`.
	Name string `yaml:"name" schema:"required,pattern=name"`
	// Commands adds new commands, by command name such as `vault login`,
	// which runs as `taito-go vault login`. Built-in commands win: a command
	// whose first word is a built-in command or a short form is an error. In
	// Taito CLI 1.x commands it runs with the address, as
	// `taito-go vault login:dev`.
	Commands map[string]Command `yaml:"commands" schema:"keys=command"`
	// Steps adds steps to the deployment workflows of `deploy` and the
	// `environment` commands, and to the workflows of the Taito CLI 1.x
	// commands, such as `env apply`.
	Steps []Step `yaml:"steps"`
	// Hooks are commands that run before or after commands, or services
	// that run while they do: the Go commands whose reference page says so,
	// the commands of plugins, and the Taito CLI 1.x commands.
	Hooks []Hook `yaml:"hooks"`
	// Providers are implementations of built-in interfaces, such as secret
	// stores.
	Providers Providers `yaml:"providers"`
	// Settings declares the values that projects give the plugin in the
	// `plugins` section of taito.yaml; steps read them from the context.
	Settings map[string]Setting `yaml:"settings" schema:"keys=settingName"`
	// Tasks are tasks that the plugin adds to the projects that use it, in
	// the format of the tasks of taito.yaml. Relative executables are
	// relative to the manifest.
	Tasks yaml.Node `yaml:"tasks"`

	// Path is the manifest file and Directory the directory that relative
	// executables are resolved against.
	Path      string `yaml:"-"`
	Directory string `yaml:"-"`
}

// Executable is what an extension runs: a command line whose first word is an
// executable, relative to the plugin directory when it starts with `./`.
type Executable struct {
	// Run is the command line to run: an executable and its arguments.
	Run []string `yaml:"run,omitempty" schema:"minItems=1"`
	// Plan is a command line that describes the step for --plan on one
	// line of stdout. Without it, plans show the run command line.
	Plan []string `yaml:"plan,omitempty"`
	// SecretEnv gives the executable secrets as environment variables:
	// `VARIABLE=SECRET`, where `SECRET` is the name of a secret of the
	// project configuration.
	SecretEnv []string `yaml:"secretEnv,omitempty" schema:"items=secretEnv"`
	// LegacyEnvironment gives the executable the `taito_*` variables of
	// Taito CLI 1.x, for scripts migrated from handler files: in the Go
	// commands those that taito.yaml gives, in 1.x commands all of them and
	// the Bash library.
	LegacyEnvironment bool `yaml:"legacyEnvironment,omitempty"`
}

// Command is a new top-level command.
type Command struct {
	// Description is shown in the help of the command.
	Description string `yaml:"description,omitempty"`
	Executable  `yaml:",inline" schema:"require=run"`
}

// Step adds a step to the workflow of a built-in command.
type Step struct {
	// Workflow is the command whose workflow the step joins: `deploy`,
	// `environment apply`, `environment down`, `environment destroy`,
	// `environment init`, `environment output` or `environment info` in a project, `zone
	// apply`, `zone destroy`, `zone init` or `zone status` in a zone, or
	// a Taito CLI 1.x command such as `env apply` or `env-apply`.
	Workflow string `yaml:"workflow" schema:"required,pattern=command"`
	// Name names the step in plans; it defaults to the executable.
	Name string `yaml:"name,omitempty" schema:"pattern=stepName" default:"the file name of the executable"`
	// After anchors the step after a step of the workflow: in the Go
	// commands a step of the deployment workflow by `KIND.NAME`
	// (`helm.web`) or kind (`helm`), in 1.x commands a built-in step by its
	// name (`secrets.generate`) or plugin and name
	// (`kubectl/secrets.generate`), and in both the step of a plugin by
	// `NAME` or `PLUGIN/NAME`. Without an anchor the step runs at the end
	// of the workflow (in 1.x commands, after the other main steps).
	After string `yaml:"after,omitempty"`
	// Before anchors the step before a built-in step, by name like `after`.
	// Set `after` or `before`, not both.
	Before string `yaml:"before,omitempty"`
	// Order is the number of a migrated handler file. In Taito CLI 1.x
	// commands it places the step among the built-in steps by their former
	// numbers when there is no anchor or the anchor is not in the workflow,
	// as handler files were. The Go commands ignore it.
	Order *int `yaml:"order,omitempty" schema:"min=0,max=99"`
	// When limits the step to some environments.
	When       Condition `yaml:"when,omitempty"`
	Executable `yaml:",inline" schema:"require=run"`
}

// Hook runs around commands: `run` before them (or after them with `phase:
// after`), `service` in the background until the command ends.
type Hook struct {
	// Commands limits the hook to commands by name, such as `deploy` or
	// `environment apply`; empty means every command. A Go command and a
	// 1.x command match only by their own names: `env apply` is not
	// `environment apply`.
	Commands []string `yaml:"commands,omitempty" schema:"items=command"`
	// Phase runs the hook before or after the command.
	Phase string `yaml:"phase,omitempty" schema:"enum=before|after" default:"before"`
	// Order places the hook among the built-in hooks of Taito CLI 1.x
	// commands by their former numbers; without it, hooks run first (or
	// last with phase after). The Go commands ignore it.
	Order *int `yaml:"order,omitempty" schema:"min=0,max=99"`
	// Service is a command line that runs in the background while the
	// command runs, such as a proxy. Set `run` or `service`, not both.
	Service []string `yaml:"service,omitempty" schema:"minItems=1"`
	// Ready tells when the service can be used.
	Ready *Ready `yaml:"ready,omitempty"`
	// When limits the hook to some environments.
	When Condition `yaml:"when,omitempty"`
	// Executable is the Run of a hook that is not a service.
	Executable `yaml:",inline"`
}

// Ready tells when a service can be used.
type Ready struct {
	// Port is a local TCP port that accepts connections once the service
	// is up.
	Port int `yaml:"port" schema:"required,min=1,max=65535"`
	// Timeout is the number of seconds to wait.
	Timeout int `yaml:"timeout,omitempty" schema:"min=0" default:"30"`
}

// Condition limits a step or hook.
type Condition struct {
	// Environments lists the environments that the step or hook runs in;
	// empty means every environment. An entry that ends in `*`, such as
	// `pr-*`, is a pattern: it matches the environments whose names start
	// with what comes before the `*`.
	Environments []string `yaml:"environments,omitempty"`
}

// Applies reports whether the condition allows env.
func (condition Condition) Applies(env string) bool {
	return len(condition.Environments) == 0 ||
		slices.ContainsFunc(
			condition.Environments,
			func(entry string) bool { return entry == env || EnvironmentMatches(entry, env) },
		)
}

// EnvironmentMatches reports whether pattern, an environment name with a
// trailing `*` such as `pr-*`, matches the environment name: name starts
// with the part before the `*`, and what the `*` matches starts with a
// letter or digit and has only letters, digits, `.`, `_` and `-`, as in
// the environment patterns of taito.yaml. A pattern never matches local,
// the environment of a command without --env. An entry without a
// trailing `*`, or with only a `*`, matches nothing.
func EnvironmentMatches(pattern, name string) bool {
	prefix, isPattern := strings.CutSuffix(pattern, "*")
	suffix, found := strings.CutPrefix(name, prefix)

	return isPattern && prefix != "" && !strings.Contains(prefix, "*") && name != "local" &&
		found && suffixPattern.MatchString(suffix)
}

// Providers are implementations of built-in interfaces, by name.
type Providers struct {
	// SecretStore maps a store name to the command line of a provider
	// executable, which the secrets of taito.yaml use with
	// `secrets.NAME.plugin.store`; see the provider protocol of the Go
	// extension SDK (package ext).
	SecretStore map[string][]string `yaml:"secretStore" schema:"keys=name,minItems=1"`
}

var (
	namePattern     = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)
	commandPattern  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*( [a-z0-9][a-z0-9-]*)*$`)
	stepNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)
	variablePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	// suffixPattern is what the * of an environment pattern matches.
	suffixPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]*$`)
)

// CommandName turns "env apply" into env-apply, the name the runtime uses.
func CommandName(command string) string {
	return strings.Join(strings.Fields(command), "-")
}

// ReadManifest reads and validates a manifest.
func ReadManifest(path string) (*Manifest, error) {
	data, err := os.ReadFile(path)

	if err != nil {
		return nil, err
	}

	manifest, err := ParseManifest(data)

	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}

	manifest.Path, manifest.Directory = path, filepath.Dir(path)

	return manifest, nil
}

// ParseManifest decodes and validates a manifest. Unknown fields are
// errors, so typos do not disable a step silently.
func ParseManifest(data []byte) (*Manifest, error) {
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)

	var manifest Manifest

	if err := decoder.Decode(&manifest); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, errors.New("the manifest is empty")
		}

		return nil, err
	}

	return &manifest, manifest.Validate()
}

// Validate checks the manifest without looking at the file system or the
// built-in workflows.
func (manifest *Manifest) Validate() error {
	var problems []error

	add := func(format string, args ...any) { problems = append(problems, fmt.Errorf(format, args...)) }

	switch manifest.Version {
	case 1:
		if len(manifest.Commands)+len(manifest.Steps)+len(manifest.Hooks)+
			len(manifest.Providers.SecretStore)+len(manifest.Settings) > 0 {
			add("commands, steps, hooks, providers and settings need version 2")
		}
	case 2:
	default:
		add("set plugin version to 1 or 2")
	}

	if !namePattern.MatchString(manifest.Name) {
		add("invalid plugin name %q", manifest.Name)
	}

	for _, name := range slices.Sorted(maps.Keys(manifest.Commands)) {
		if !commandPattern.MatchString(name) {
			add("command %q: use lowercase words", name)
		}

		if err := manifest.Commands[name].check(); err != nil {
			add("command %q: %w", name, err)
		}
	}

	for index, step := range manifest.Steps {
		label := fmt.Sprintf("steps[%d]", index)

		switch {
		case !commandPattern.MatchString(strings.TrimSpace(step.Workflow)):
			add("%s: set workflow to a command such as \"deploy\" or \"environment apply\"", label)
		case step.After != "" && step.Before != "":
			add("%s: set after or before, not both", label)
		case step.Name != "" && !stepNamePattern.MatchString(step.Name):
			add("%s: invalid name %q", label, step.Name)
		case !validOrder(step.Order):
			add("%s: set order between 0 and 99", label)
		}

		if err := step.check(); err != nil {
			add("%s: %w", label, err)
		}
	}

	for index, hook := range manifest.Hooks {
		label := fmt.Sprintf("hooks[%d]", index)

		for _, command := range hook.Commands {
			if !commandPattern.MatchString(command) {
				add("%s: invalid command %q", label, command)
			}
		}

		for _, err := range hook.check() {
			add("%s: %w", label, err)
		}
	}

	for _, name := range slices.Sorted(maps.Keys(manifest.Providers.SecretStore)) {
		if !namePattern.MatchString(name) {
			add("providers.secretStore: invalid name %q", name)
		}

		if line := manifest.Providers.SecretStore[name]; len(line) == 0 || line[0] == "" {
			add("providers.secretStore.%s: set the provider command", name)
		} else if outsidePlugin(line[0]) {
			add("providers.secretStore.%s: %s", name, outsideMessage("the provider", line[0]))
		}
	}

	for _, name := range manifest.SettingNames() {
		if !settingNamePattern.MatchString(name) {
			add("settings: invalid name %q", name)
		}

		if err := manifest.Settings[name].check(); err != nil {
			add("settings.%s: %w", name, err)
		}
	}

	return errors.Join(problems...)
}

// check returns every problem of a hook.
func (hook Hook) check() []error {
	var problems []error

	add := func(message string) { problems = append(problems, errors.New(message)) }
	service := len(hook.Service) > 0

	switch {
	case service && len(hook.Run) > 0:
		add("set run or service, not both")
	case !service && len(hook.Run) == 0:
		add("set run or service")
	case service && hook.Service[0] == "":
		add("set service to a command line")
	case service && outsidePlugin(hook.Service[0]):
		add(outsideMessage("service", hook.Service[0]))
	case !service:
		if err := hook.Executable.check(); err != nil {
			problems = append(problems, err)
		}
	}

	if service {
		// A service runs with the plain environment of the command.
		if hook.Phase != "" {
			add("a service runs for the whole command and has no phase")
		}

		if len(hook.Plan) > 0 || len(hook.SecretEnv) > 0 || hook.LegacyEnvironment {
			add("a service takes no plan, secretEnv or legacyEnvironment")
		}
	}

	if !validOrder(hook.Order) {
		add("set order between 0 and 99")
	}

	if hook.Phase != "" && hook.Phase != "before" && hook.Phase != "after" {
		add("set phase to before or after")
	}

	if ready := hook.Ready; ready != nil {
		if !service {
			add("ready needs a service")
		}

		if ready.Port <= 0 || ready.Port > 65535 || ready.Timeout < 0 {
			add("ready needs a port between 1 and 65535 and a non-negative timeout")
		}
	}

	return problems
}

func validOrder(order *int) bool {
	return order == nil || *order >= 0 && *order <= 99
}

func (executable Executable) check() error {
	if len(executable.Run) == 0 || executable.Run[0] == "" {
		return errors.New("set run to a command line")
	}

	if len(executable.Plan) > 0 && executable.Plan[0] == "" {
		return errors.New("set plan to a command line")
	}

	if outsidePlugin(executable.Run[0]) {
		return errors.New(outsideMessage("run", executable.Run[0]))
	}

	if len(executable.Plan) > 0 && outsidePlugin(executable.Plan[0]) {
		return errors.New(outsideMessage("plan", executable.Plan[0]))
	}

	for _, entry := range executable.SecretEnv {
		if variable, secret, ok := strings.Cut(
			entry,
			"=",
		); !ok || !variablePattern.MatchString(variable) ||
			secret == "" {
			return fmt.Errorf("secretEnv %q: use VARIABLE=SECRET", entry)
		}
	}

	return nil
}

// PluginRelative reports whether executable is a path relative to the
// plugin directory: a path with a / that is not absolute, such as
// ./bin/notify or bin/notify. A name without a /, such as make, is found
// on PATH. The executables of manifests and the commands of plugin tasks
// follow this rule alike.
func PluginRelative(executable string) bool {
	return strings.Contains(executable, "/") && !filepath.IsAbs(filepath.FromSlash(executable))
}

// OutsidePlugin reports whether a relative executable leaves the plugin
// directory, which may be a fetched copy of the plugin.
func OutsidePlugin(executable string) bool {
	return PluginRelative(executable) && !filepath.IsLocal(filepath.FromSlash(executable))
}

func outsidePlugin(executable string) bool { return OutsidePlugin(executable) }

func outsideMessage(field, executable string) string {
	return fmt.Sprintf(
		"%s %q is outside the plugin directory; ./ paths are relative to it",
		field,
		executable,
	)
}

// Resolve returns a command line with an executable relative to the
// plugin directory made absolute; see PluginRelative.
func (manifest *Manifest) Resolve(line []string) []string {
	if len(line) == 0 {
		return nil
	}

	resolved := slices.Clone(line)

	if PluginRelative(resolved[0]) {
		resolved[0] = filepath.Join(manifest.Directory, filepath.FromSlash(resolved[0]))
	}

	return resolved
}

// StepsOf returns the indexes of the steps of command, in manifest order.
func (manifest *Manifest) StepsOf(command string) []int {
	var indexes []int

	for index, step := range manifest.Steps {
		if CommandName(step.Workflow) == command {
			indexes = append(indexes, index)
		}
	}

	return indexes
}

// HooksOf returns the indexes of the hooks of command, in manifest order.
func (manifest *Manifest) HooksOf(command string) []int {
	var indexes []int

	for index, hook := range manifest.Hooks {
		if len(hook.Commands) == 0 || slices.ContainsFunc(hook.Commands, func(name string) bool {
			return CommandName(name) == command
		}) {
			indexes = append(indexes, index)
		}
	}

	return indexes
}

// CommandOf returns the command that the manifest adds under its runtime
// name, such as vault-login.
func (manifest *Manifest) CommandOf(command string) (string, Command, bool) {
	for _, name := range slices.Sorted(maps.Keys(manifest.Commands)) {
		if CommandName(name) == command {
			return name, manifest.Commands[name], true
		}
	}

	return "", Command{}, false
}

// StepName names a step in plans.
func (step Step) StepName() string {
	if step.Name != "" {
		return step.Name
	}

	return filepath.Base(step.Run[0])
}
