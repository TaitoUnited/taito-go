package project

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/TaitoUnited/taito-go/internal/cliname"
	"github.com/TaitoUnited/taito-go/internal/extension/remote"
)

const ConfigName = "taito.yaml"
const LegacyConfigName = "taito-config.sh"

var ErrConfigNotFound = errors.New("no " + ConfigName + " found")

var namePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]*$`)
var environmentVariableName = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

// config is the shape of taito.yaml without its environments section. Each
// environment is a partial config that is deep-merged onto the root before
// decoding, so every section supports the same override rules.
type config struct {
	// Version is the format version of taito.yaml. It is required, and only
	// version 1 exists.
	Version int `yaml:"version" schema:"required,enum=1"`
	// Name is the name of the project, such as `shop`. Settings can use it
	// as `${project.name}`, which lets the organization defaults name
	// resources after the project, and tasks get it in TAITO_PROJECT.
	Name string `yaml:"name" schema:"pattern=name"`
	// Defaults selects the files whose settings taito.yaml is merged onto:
	// the organization defaults that the project names, and whether the
	// developer's own files apply.
	Defaults *DefaultsSettings `yaml:"defaults"`
	// Variables are values of the project that its files read and that
	// taito.yaml has no setting for, such as a domain name, by name. A
	// value is a string, a number or a boolean. Never put a credential
	// here: use `secrets`.
	Variables map[string]any `yaml:"variables" schema:"keys=projectVariable"`
	// Plugins lists the plugins of the project: manifest paths relative to
	// the project root, remote plugin sources, or mappings that also give
	// the plugin settings and limit it to environments.
	Plugins []PluginEntry `yaml:"plugins"`
	// Databases configures the databases of the project by target name, as
	// the `taito-go database` commands address them.
	Databases map[string]Database `yaml:"databases" schema:"keys=name"`
	// SecretDefaults gives the store of the secrets that set none, and the
	// settings that the secrets of a store share, with templates that name
	// each secret, so that a secret needs only its name under secrets.
	SecretDefaults *SecretDefaults `yaml:"secretDefaults"`
	// Secrets maps secret names to where their values are stored.
	Secrets map[string]Secret `yaml:"secrets" schema:"keys=name"`
	// Images configures the container images that `taito-go image bake` builds
	// and `taito-go image promote` copies, by target name.
	Images map[string]Image `yaml:"images" schema:"keys=name"`
	// Deployments configures Terraform modules, Helm releases and the
	// workflows that run them.
	Deployments Deployments `yaml:"deployments"`
	// CloudRun selects the Google Cloud Run services of the `taito-go
	// cloud-run` commands.
	CloudRun *CloudRun `yaml:"cloudRun"`
	// Kubernetes selects the cluster, namespace and workloads of the `taito-go
	// kubernetes` commands, Helm releases and Kubernetes secrets.
	Kubernetes *Kubernetes `yaml:"kubernetes"`
	// Compose configures the Docker Compose project of the `taito-go compose`
	// commands.
	Compose *Compose `yaml:"compose"`
	// Tasks are project commands, such as linting or loading test data, that
	// `taito-go task run` runs, by name.
	Tasks map[string]Task `yaml:"tasks" schema:"keys=name"`
	// Tools tells which versions of the tools the project needs, for `taito-go
	// doctor` to check.
	Tools *Tools `yaml:"tools"`
	// Links are URLs of the project, such as the application, admin pages
	// and dashboards, that `taito-go links` lists and `taito-go open` opens, by
	// name.
	Links map[string]Link `yaml:"links" schema:"keys=name"`
	// Branch is the Git branch of the environment, such as `main` for
	// prod, in a project whose CI/CD deploys an environment when its branch
	// gets commits. Set it under `environments.NAME`.
	Branch string `yaml:"branch" schema:"pattern=branch"`
	// Promote configures `taito-go promote`, which moves the branch of the
	// environment to the commit of the branch of another environment. Set
	// it under `environments.NAME`.
	Promote *Promote `yaml:"promote"`
	// Agents is the policy for AI agents: the environments that an agent
	// may change with the commands of Taito, and whether it may print
	// secret values.
	Agents *Agents `yaml:"agents"`
	// Zone makes the directory an infrastructure zone instead of a project.
	Zone *Zone `yaml:"zone"`
	// Bash holds the settings of taito-config.sh in the draft with which
	// config migrate checks its conversion. A taito.yaml cannot set it.
	Bash *bashSettings `yaml:"legacy" schema:"internal"`
}

// rootOnly lists the keys an environment cannot override. An environment
// overrides the settings of plugins by plugin name instead (pluginOverride).
var rootOnly = []string{"version", "name", "defaults", "environments", "zone", "agents"}

// Task is a project command that `taito-go task run` runs.
type Task struct {
	// Image runs the task with docker run in a container of this image,
	// with the project mounted at /project, instead of on the host.
	Image string `yaml:"image" schema:"pattern=imageReference"`
	// Description is shown by `taito-go task list`.
	Description string `yaml:"description"`
	// WorkingDirectory is where the task runs, relative to the project
	// root.
	WorkingDirectory string `yaml:"workingDirectory" default:"the project root"`
	// Compose runs the task in a service of a Compose file, with docker
	// compose run or exec on the Docker engine of this computer, instead of
	// on the host. It cannot be combined with `image`.
	Compose *TaskCompose `yaml:"compose,omitempty"`
	// Command is what the task runs: a string, which runs in a shell with
	// `sh -c`, or a list of an executable and its arguments, which runs
	// without a shell. Arguments given to `taito-go task run` are added to
	// the end, unless a string says where they go, with `"$@"` or `$1`. A
	// string whose end takes none, such as one of several lines, needs
	// that to take arguments. A task has `command` or `commands`; a task
	// with `compose` may leave both out, to run the command of the
	// service.
	Command Command `yaml:"command,omitempty"`
	// Commands are the steps of the task, which run one after another:
	// each is a command, as a string or a list, or a mapping with `task`,
	// to run another task, or `parallel`, to run several at the same time.
	// The task stops at the first step that fails. Arguments given to
	// `taito-go task run` go to the steps whose string references them,
	// with `"$@"` or `$1`. A task of several steps without a reference
	// takes none.
	Commands []Step `yaml:"commands,omitempty" schema:"minItems=1"`
	// Deps are tasks that run before this one, in the order written. A
	// task runs once as a dependency, however many tasks of the run name
	// it.
	Deps []string `yaml:"deps,omitempty" schema:"items=taskReference,unique"`
	// Env sets environment variables for the steps of the task, over the
	// variables of the project. Keep secrets in `secretRefs`.
	Env map[string]string `yaml:"env,omitempty" schema:"keys=variable"`
	// Requires lists environment variables that must be set when the task
	// runs, each as a name or as a mapping with the values that it may
	// have. A value is given as `NAME=value` before the other arguments
	// of `taito-go task run`, or in the environment.
	Requires []Requirement `yaml:"requires,omitempty"`
	// Preconditions are checks that run before the dependencies and the
	// steps. The task does not start when one fails.
	Preconditions []Precondition `yaml:"preconditions,omitempty"`
	// Confirm is a question that is asked before the task runs, such as
	// `Release to production?`. The task runs on yes, and with `--yes`.
	Confirm string `yaml:"confirm,omitempty"`
	// Finally are steps that run after the steps of the task, also when
	// one of them failed, such as to remove what the task created.
	Finally []Action `yaml:"finally,omitempty"`
	// Aliases are other names of the task.
	Aliases []string `yaml:"aliases,omitempty" schema:"items=name,unique"`
	// Internal hides the task from `taito-go task list` and refuses to
	// run it by name: other tasks run it.
	Internal bool `yaml:"internal,omitempty"`
	// Effect tells what running the task changes, for the tools that
	// decide whether an AI agent may run it: `read` changes nothing,
	// `local` changes only this computer whatever `--env` is, `change`
	// changes the environment that it runs for, and `destructive` removes
	// data or resources of that environment.
	Effect string `yaml:"effect,omitempty" schema:"enum=read|local|change|destructive" default:"change"`
	// SecretEnv lists environment variables that must be set when the task
	// runs; their values are passed on to it, and the task fails to start
	// without them.
	SecretEnv []string `yaml:"secretEnv" schema:"items=variable,unique"`
	// SecretRefs maps environment variables of the task to names of
	// secrets, whose values Taito reads from their store when the task runs.
	SecretRefs map[string]string `yaml:"secretRefs" schema:"keys=variable,values=name"`
	// SecretFiles maps file names, of letters, digits, `.`, `_` and `-`,
	// to names of secrets. Before the task
	// starts, Taito reads the secrets from their stores and writes each to
	// its file, with mode 0600, in a temporary directory that only you can
	// read, and removes the directory when the task ends. The task finds
	// the directory in the environment variable `TAITO_SECRET_FILES`,
	// which a Compose file of a `compose` task can read too, such as in
	// `file: ${TAITO_SECRET_FILES}/database-password` of a secret. In a
	// container of `image`, the directory is mounted read-only.
	SecretFiles map[string]string `yaml:"secretFiles,omitempty" schema:"keys=name,values=name"`
}

// TaskCompose tells how a task runs in a service of a Compose file.
type TaskCompose struct {
	// Service is the Compose service that the task runs in.
	Service string `yaml:"service" schema:"required,pattern=noSpace"`
	// Files are the Compose files, relative to the project root, such as
	// one for the test runners of CI/CD.
	Files []string `yaml:"files,omitempty" schema:"items=relativePath" default:"compose.files of the environment"`
	// ProjectName is the Compose project name.
	ProjectName string `yaml:"projectName,omitempty" schema:"pattern=composeProject" default:"compose.projectName with the files of the environment; otherwise chosen by Docker Compose: COMPOSE_PROJECT_NAME or the directory name"`
	// Exec runs the command in the running container of the service, with
	// docker compose exec, and needs a `command`. Without it, the task runs
	// in a new container, with docker compose run --rm, which starts the
	// services that the service depends on and removes the container
	// afterwards.
	Exec bool `yaml:"exec,omitempty"`
}

// SecretFilesVariable is the environment variable that tells a task the
// directory of its secretFiles.
const SecretFilesVariable = "TAITO_SECRET_FILES"

// File is a project configuration whose base settings are valid. Environments
// are validated when they are resolved, or all at once by Validate.
type File struct {
	Path string
	root *yaml.Node
	// environments holds the entries of the environments section, by
	// environment name or pattern, such as pr-*.
	environments map[string]*yaml.Node
	// extends holds the environment that each entry extends, if any.
	extends map[string]string
	// pluginOverlays holds environments.ENV.plugins, which is not merged
	// like the rest of an environment: plugins is a list.
	pluginOverlays map[string]*yaml.Node
	plugins        []projectPlugin
	tasks          map[string]pluginTask
	// unfetched are the remote plugins that the cache does not have.
	unfetched []remote.Source
	options   LoadOptions
	// name is the name of the project, what ${project.name} stands for.
	name string
	// layers are the files that make up the configuration, and origins
	// the nodes that the defaults and overrides files added, with their
	// path. layerNodes holds the settings of each of those files by path.
	layers     []Layer
	origins    map[*yaml.Node]string
	layerNodes map[string]*yaml.Node
	// projectRoot is the base settings of taito.yaml alone, without the
	// defaults, and overrides the settings of taito.user.yaml, which are
	// merged onto local last.
	projectRoot, overrides *yaml.Node
	// parts are the files of PartsDirectory that were joined with
	// taito.yaml, and partNodes their nodes, with the path of their file.
	parts     []string
	partNodes map[*yaml.Node]string
	// document is taito.yaml as it was read, with the parts joined.
	document *yaml.Node
}

// LoadOptions selects how a configuration loads its remote plugins and
// which files of the developer it reads.
type LoadOptions struct {
	// Plugins returns the manifest of a remote plugin source, fetching it
	// when needed. Nil looks in the cache only: a plugin that is not
	// fetched is left out and listed by Unfetched.
	Plugins func(remote.Source) (string, error)
	// Defaults returns the file of remote organization defaults, fetching
	// it when needed; nil uses Plugins. Unlike a plugin, organization
	// defaults that cannot be found are an error.
	Defaults func(remote.Source) (string, error)
	// UserDefaults is the user defaults file to merge under the project,
	// such as ~/.taito/defaults.yaml, or empty for none. A missing file is
	// none, unless RequireUserDefaults is set.
	UserDefaults        string
	RequireUserDefaults bool
	// UserOverrides reads taito.user.yaml next to taito.yaml for local.
	UserOverrides bool
	// draft allows the legacy section, with which config migrate checks
	// its conversion.
	draft bool
}

// Effective is the configuration for one environment. Each Resolve call
// decodes fresh values, so callers may keep or change them freely.
type Effective struct {
	Path        string
	Directory   string
	Environment string
	// Pattern is the entry of the environments section that Environment
	// matched, such as pr-* for pr-123, or empty for an environment that
	// taito.yaml names.
	Pattern string
	// Implicit reports that the command named no environment, so that
	// Environment is LocalEnvironment by default. Such a command never
	// reaches a remote provider; see RemoteStore and Database.RemoteProxy.
	Implicit bool
	Version  int
	// Name is the name of the project, if taito.yaml sets one.
	Name string
	// Layers are the files that make up the configuration of the
	// environment, from the lowest precedence to the highest, and Origins
	// the settings that a defaults or overrides file set, by dotted path,
	// such as tools.versions.terraform, with the file.
	Layers  []Layer
	Origins map[string]string
	// Parts are the files of .taito that were joined with
	// taito.yaml.
	Parts []string
	// Variables are the variables section of the environment, with the
	// references between the variables replaced, and VariableSources
	// where each got its value: a defaults or overrides file, or the
	// section of taito.yaml, such as environments.dev.variables.
	Variables       map[string]string
	VariableSources map[string]string
	CloudRun        *CloudRun
	Databases       map[string]Database
	// Secrets are the secrets of the environment with secretDefaults
	// applied, as if each set its store settings itself, and
	// SecretDefaults the secretDefaults section that was applied.
	Secrets        map[string]Secret
	SecretDefaults *SecretDefaults
	Images         map[string]Image
	Deployments    Deployments
	Compose        *Compose
	// Worktree is the linked git worktree that the local stack of the
	// configuration belongs to, or nil in the main checkout and where
	// worktrees do not apply.
	Worktree   *Worktree
	Kubernetes *Kubernetes
	Tasks      map[string]ResolvedTask
	// DisabledTasks are the tasks of plugins that do not apply to the
	// environment.
	DisabledTasks map[string]DisabledTask
	// Plugins are the plugins of taito.yaml that apply to the environment,
	// in the order of plugins.
	Plugins []Plugin
	Links   map[string]Link
	// Branch is the Git branch of the environment, and Promote how the
	// branch of another environment is promoted to it.
	Branch  string
	Promote *Promote
	Tools   *Tools
	// Agents is the policy for AI agents, the same in every environment.
	Agents *Agents
	Zone   *Zone
	// bash is set only in the drafts of config migrate.
	bash *bashSettings
}

type ResolvedTask struct {
	Task
	Manifest string
	Sources  []string
	// AliasOf is the name of the task that this entry is an alias of, or
	// "" for the task under its own name.
	AliasOf string
}

// LoadFrom reads the nearest taito.yaml from directory upwards.
func LoadFrom(directory string) (File, error) {
	return LoadFromWith(directory, LoadOptions{})
}

// LoadFromWith is LoadFrom with options.
func LoadFromWith(directory string, options LoadOptions) (File, error) {
	path, err := Find(directory, ConfigName)

	if err != nil {
		return File{}, err
	}

	// A taito-config.sh nearer than any taito.yaml is a project of the Bash
	// version, which no command runs before it is migrated.
	bash, err := Find(directory, LegacyConfigName)

	if err != nil {
		return File{}, err
	}

	if bash != "" && (path == "" || len(filepath.Dir(bash)) > len(filepath.Dir(path))) {
		return File{}, fmt.Errorf(
			"%w from %s: %s is the configuration of the Bash version of Taito CLI, which this "+
				"version does not read. Convert it with '%s config migrate' (%s)",
			ErrConfigNotFound, directory, bash, cliname.Command, MigrationGuide,
		)
	}

	if path == "" {
		return File{}, fmt.Errorf("%w from %s", ErrConfigNotFound, directory)
	}

	return LoadFileWith(path, options)
}

// LoadFile reads a configuration, with the remote plugins that the cache
// has.
func LoadFile(path string) (File, error) {
	return LoadFileWith(path, LoadOptions{})
}

// LoadFileWith is LoadFile with options.
func LoadFileWith(path string, options LoadOptions) (File, error) {
	data, err := os.ReadFile(path)

	if err != nil {
		return File{}, fmt.Errorf("open configuration: %w", err)
	}

	return parse(path, data, options)
}

// parse reads a configuration, loads its plugins and validates the base
// settings. Environments are only checked for their shape here.
func parse(path string, data []byte, options LoadOptions) (File, error) {
	document, err := readDocument(bytes.NewReader(data))

	if err == nil {
		err = expandSecretTypes(document)
	}

	if err != nil {
		return File{}, source{path: path}.report(err)
	}

	file := File{
		Path:           path,
		environments:   map[string]*yaml.Node{},
		extends:        map[string]string{},
		pluginOverlays: map[string]*yaml.Node{},
		options:        options,
	}

	if document.Kind != yaml.MappingNode {
		return File{}, file.report(
			"",
			nil,
			positioned(document, errors.New("the configuration must be a mapping")),
		)
	}

	// The parts are joined first: the rest reads one configuration. A
	// draft of config migrate is checked alone.
	if !options.draft {
		if err := file.addParts(document); err != nil {
			return File{}, err
		}
	}

	file.document = document

	root := *document
	root.Content = nil

	var problems []error
	var environments *yaml.Node

	for index := 0; index+1 < len(document.Content); index += 2 {
		key, value := document.Content[index], document.Content[index+1]

		switch {
		case key.Value != "environments":
			root.Content = append(root.Content, key, value)
		case environments != nil:
			// checkFields reports the other repeated keys, but it does not see
			// environments.
			problems = append(
				problems,
				positioned(
					key,
					fmt.Errorf(
						"mapping key %q already defined at line %d",
						key.Value,
						environments.Line,
					),
				),
			)
		default:
			environments = key

			problems = append(problems, file.addEnvironments(value)...)
		}
	}

	settings, settingsNode, headerProblems := file.readHeader(&root)
	problems = append(problems, headerProblems...)
	file.root = &root

	if err := errors.Join(problems...); err != nil {
		return File{}, file.report("", nil, err)
	}

	file.projectRoot = &root
	merged, err := file.loadLayers(&root, settings, settingsNode)

	if err != nil {
		return File{}, err
	}

	file.root = merged

	// The base configuration alone is checked as local, the environment
	// that it is without overrides.
	node, substituted := file.vars(LocalEnvironment).substitute(file.root)
	node, variables, undefined := expandVariables(node)

	if err := errors.Join(append(substituted, undefined...)...); err != nil {
		return File{}, file.report("", nil, err)
	}

	base, node, err := file.decode("", node)

	if err != nil {
		return File{}, err
	}

	if base.Version != 1 {
		return File{}, file.report("", file.root, entry(errors.New("set version to 1"), "version"))
	}

	if err := file.loadPlugins(base.Plugins); err != nil {
		return File{}, err
	}

	if err := file.validate("", "", node, base); err != nil {
		return File{}, err
	}

	if _, err := file.resolvePlugins("", nil, file.vars(LocalEnvironment), variables); err != nil {
		return File{}, file.report("", nil, err)
	}

	return file, nil
}

// readHeader reads the name and defaults settings of root, the base
// settings of taito.yaml, which must be known before the defaults files
// are merged and variables replaced.
func (file *File) readHeader(root *yaml.Node) (*DefaultsSettings, *yaml.Node, []error) {
	var problems []error

	if key, complete := walk(root, []string{"name"}); complete && key != nil {
		value := dereference(root.Content[keyIndex(root, "name")+1])

		if value.Kind != yaml.ScalarNode || value.ShortTag() != "!!str" || !ValidName(value.Value) {
			problems = append(
				problems,
				positioned(value, errors.New("name must be the name of the project, such as shop: "+
					"letters, digits, ., _ and -, starting with a letter or digit")),
			)
		} else {
			file.name = value.Value
		}
	}

	index := keyIndex(root, "defaults")

	if index < 0 {
		return nil, nil, problems
	}

	node := dereference(root.Content[index+1])

	if isNull(node) {
		return nil, nil, problems
	}

	var settings DefaultsSettings

	if errs := checkFields(node, reflect.TypeFor[DefaultsSettings]()); len(errs) > 0 {
		return nil, nil, append(problems, errs...)
	}

	if err := node.Decode(&settings); err != nil {
		return nil, nil, append(problems, positioned(node, fmt.Errorf("defaults: %w", err)))
	}

	return &settings, node, problems
}

func (file *File) addEnvironments(node *yaml.Node) []error {
	node = dereference(node)

	if isNull(node) {
		return nil
	}

	if node.Kind != yaml.MappingNode {
		return []error{
			positioned(node, errors.New("environments must map environment names to settings")),
		}
	}

	var problems []error

	keys := map[string]*yaml.Node{}

	for index := 0; index+1 < len(node.Content); index += 2 {
		key, value := node.Content[index], dereference(node.Content[index+1])

		switch {
		case key.Value == "*":
			problems = append(
				problems,
				positioned(
					key,
					fmt.Errorf(
						"invalid environment pattern %q: a pattern needs a prefix before its *, "+
							"such as pr-*",
						key.Value,
					),
				),
			)

			continue
		case !environmentKey.MatchString(key.Value):
			problems = append(
				problems,
				positioned(
					key,
					fmt.Errorf(
						"invalid environment name %q: use a name, or for a pattern a prefix "+
							"that ends in -, . or _ and a trailing *, such as pr-*",
						key.Value,
					),
				),
			)

			continue
		case file.environments[key.Value] != nil:
			problems = append(
				problems,
				positioned(key, fmt.Errorf("environment %q is defined more than once", key.Value)),
			)

			continue
		case isNull(value):
			value = &yaml.Node{Kind: yaml.MappingNode, Line: key.Line, Column: key.Column}
		case value.Kind != yaml.MappingNode:
			problems = append(
				problems,
				positioned(value, fmt.Errorf("environment %q must be a mapping", key.Value)),
			)

			continue
		}

		for _, name := range rootOnly {
			if field, _ := walk(value, []string{name}); field != nil {
				problems = append(
					problems,
					positioned(field, fmt.Errorf("environment %q cannot set %s", key.Value, name)),
				)
			}
		}

		if index := keyIndex(value, "extends"); index >= 0 {
			target := dereference(value.Content[index+1])
			value = &yaml.Node{
				Kind:    value.Kind,
				Tag:     value.Tag,
				Line:    value.Line,
				Column:  value.Column,
				Content: slices.Delete(slices.Clone(value.Content), index, index+2),
			}

			if target.Kind != yaml.ScalarNode || target.ShortTag() != "!!str" ||
				!environmentKey.MatchString(target.Value) {
				problems = append(
					problems,
					positioned(
						target,
						fmt.Errorf("environment %q: extends must name an environment", key.Value),
					),
				)

				continue
			}

			file.extends[key.Value] = target.Value
		}

		if index := keyIndex(value, "plugins"); index >= 0 {
			plugins := dereference(value.Content[index+1])
			value = &yaml.Node{
				Kind:    value.Kind,
				Tag:     value.Tag,
				Line:    value.Line,
				Column:  value.Column,
				Content: slices.Delete(slices.Clone(value.Content), index, index+2),
			}

			if !isNull(plugins) && plugins.Kind != yaml.MappingNode {
				problems = append(
					problems,
					positioned(
						plugins,
						fmt.Errorf(
							"environment %q: plugins must map plugin names to settings",
							key.Value,
						),
					),
				)

				continue
			}

			problems = append(
				problems,
				checkFields(plugins, reflect.TypeFor[map[string]pluginOverride]())...)
			problems = append(problems, checkPluginOverrides(key.Value, plugins)...)
			file.pluginOverlays[key.Value] = plugins
		}

		file.environments[key.Value] = value
		keys[key.Value] = key
	}

	return append(problems, file.checkEnvironments(keys)...)
}

// LocalEnvironment is the environment of a command that names none.
const LocalEnvironment = "local"

// Resolve merges the named environment onto the base configuration and
// validates the result. An empty name is LocalEnvironment, which needs no
// entry under environments: without one it is the base configuration. A
// name that taito.yaml does not define resolves through the pattern that
// matches it, such as pr-* for pr-123.
func (file File) Resolve(name string) (Effective, error) {
	implicit := name == ""
	name = cmp.Or(name, LocalEnvironment)
	key, found := file.match(name)

	if !found && name != LocalEnvironment {
		return Effective{}, file.undefinedEnvironment(name)
	}

	config, err := file.resolve(name, key)
	config.Implicit = implicit && err == nil

	return config, err
}

// ResolveBase resolves the base configuration, without the overrides of
// any environment, for a command that runs for an environment that
// taito.yaml does not define, such as zone. name is what ${env.name}
// stands for, local when it is empty. Its
// Environment is empty.
func (file File) ResolveBase(name string) (Effective, error) {
	config, err := file.resolve(cmp.Or(name, LocalEnvironment), "")
	config.Environment = ""

	return config, err
}

// resolve merges the overrides of key, the entry of the environments
// section that environment name resolves to, onto the base configuration.
// The problems of a configuration without overrides were found where the
// base configuration is, so they name no environment.
func (file File) resolve(name, key string) (Effective, error) {
	chain := file.chain(key)
	vars := file.vars(name)
	node, problems := vars.substitute(file.root)
	label := ""

	for _, entry := range chain {
		overlay, errs := file.variables(name, entry).substitute(file.environments[entry])
		node, label = merge(node, overlay), name

		problems = append(problems, errs...)
	}

	// Each developer's overrides of local come last, as
	// taito-user-config.sh did in Taito CLI (Bash).
	if name == LocalEnvironment && file.overrides != nil {
		overlay, errs := vars.substitute(file.overrides)
		node, label = merge(node, overlay), name

		problems = append(problems, errs...)
	}

	node, variables, undefined := expandVariables(node)

	if err := errors.Join(append(problems, undefined...)...); err != nil {
		return Effective{}, file.report(label, nil, err)
	}

	data, node, err := file.decode(label, node)

	if err != nil {
		return Effective{}, err
	}

	if err := file.validate(name, label, node, data); err != nil {
		return Effective{}, err
	}

	if name == LocalEnvironment && len(file.layerNodes) > 0 {
		if err := file.checkLocalLayers(data, file.projectOnly(name, chain)); err != nil {
			return Effective{}, file.report(label, nil, err)
		}
	}

	plugins, err := file.resolvePlugins(name, chain, vars, variables)

	if err != nil {
		return Effective{}, file.report(name, nil, err)
	}

	tasks := make(map[string]ResolvedTask, len(data.Tasks)+len(file.tasks))
	disabled := map[string]DisabledTask{}

	for qualified, task := range file.tasks {
		if !task.applies(name) {
			disabled[qualified] = DisabledTask{task.plugin, task.environments}
			continue
		}

		tasks[qualified] = ResolvedTask{
			Task:     task.Task,
			Manifest: task.manifest,
			Sources:  []string{task.manifest},
		}
	}

	for taskName, task := range data.Tasks {
		resolved := ResolvedTask{Task: task}

		if key, complete := walk(file.root, []string{"tasks", taskName}); complete && key != nil {
			resolved.Sources = append(resolved.Sources, "tasks."+taskName)
		}

		for _, entry := range chain {
			if found, complete := walk(
				file.environments[entry],
				[]string{"tasks", taskName},
			); complete &&
				found != nil {
				resolved.Sources = append(
					resolved.Sources,
					"environments."+entry+".tasks."+taskName,
				)
			}
		}

		tasks[taskName] = resolved
	}

	// An alias is an entry of its own, so that everything that looks a
	// task up by name finds it.
	for _, taskName := range slices.Sorted(maps.Keys(tasks)) {
		for _, alias := range tasks[taskName].Aliases {
			if _, taken := tasks[alias]; !taken && tasks[taskName].AliasOf == "" {
				aliased := tasks[taskName]
				aliased.AliasOf = taskName
				tasks[alias] = aliased
			}
		}
	}

	origins := file.originsOf(node)

	return Effective{
		Path:            file.Path,
		Directory:       filepath.Dir(file.Path),
		Environment:     name,
		Pattern:         file.PatternOf(name),
		Version:         data.Version,
		Name:            file.name,
		Layers:          file.layersOf(name),
		Parts:           file.Parts(),
		Origins:         origins,
		Variables:       variables,
		VariableSources: file.variableSources(name, chain, variables, origins),
		CloudRun:        data.CloudRun,
		Databases:       data.Databases,
		Secrets:         data.Secrets,
		SecretDefaults:  data.SecretDefaults,
		Images:          data.Images,
		Deployments:     data.Deployments,
		Compose:         data.Compose,
		Kubernetes:      data.Kubernetes,
		Tasks:           tasks,
		DisabledTasks:   disabled,
		Plugins:         plugins,
		Links:           data.Links,
		Branch:          data.Branch,
		Promote:         data.Promote,
		Tools:           data.Tools,
		Agents:          data.Agents,
		Zone:            data.Zone,
		bash:            data.Bash,
	}, nil
}

// Validate resolves every environment, local when it is not defined, and
// each pattern with its sample name, such as pr-1 for pr-*, and reports
// all problems at once.
func (file File) Validate() error {
	var problems []error

	names := file.Environments()

	if !slices.Contains(names, LocalEnvironment) {
		names = append(names, LocalEnvironment)
	}

	for _, sample := range file.Samples("") {
		if sample.Name != sample.Entry {
			names = append(names, sample.Name)
		}
	}

	for _, name := range names {
		if _, err := file.Resolve(name); err != nil {
			problems = append(problems, err)
		}
	}

	return errors.Join(problems...)
}

// Environments lists the environments that taito.yaml defines by name,
// sorted, without the patterns.
func (file File) Environments() []string {
	return slices.DeleteFunc(file.keys(), IsEnvironmentPattern)
}

// undefinedEnvironment reports that name is not an environment of the
// file, with the closest one and the ones it defines.
func (file File) undefinedEnvironment(name string) error {
	// A name with the prefix of a pattern, but not a suffix that the
	// pattern matches, such as pr--x for pr-*.
	for _, pattern := range file.Patterns() {
		if prefix := strings.TrimSuffix(
			pattern,
			"*",
		); ValidName(name) && strings.HasPrefix(name, prefix) &&
			name != prefix {
			return fmt.Errorf(
				"environment %q is not defined: pattern %s matches only names whose part after %s starts with a letter or digit, "+
					"such as %s; choose such a name",
				name,
				pattern,
				prefix,
				SampleEnvironment(pattern),
			)
		}
	}

	return UndefinedEnvironment(name, file.keys())
}

// UndefinedEnvironment reports that name is not one of the environments
// that taito.yaml defines, with the closest one and the defined ones.
func UndefinedEnvironment(name string, environments []string) error {
	if len(environments) == 0 {
		return fmt.Errorf(
			"environment %q is not defined: %s defines no environments; add it under environments",
			name,
			ConfigName,
		)
	}

	return fmt.Errorf(
		"environment %q is not defined%s\ndefined environments: %s; add a new one, or a pattern such as pr-*, "+
			"under environments in %s",
		name,
		suggestion(name, environments),
		strings.Join(environments, ", "),
		ConfigName,
	)
}

// decode checks the fields of node, a configuration whose variables are
// replaced, applies secretDefaults to its secrets and decodes it. It
// returns node with secretDefaults applied, which the problems of the
// configuration are located in.
func (file File) decode(environment string, node *yaml.Node) (config, *yaml.Node, error) {
	if index := keyIndex(node, "legacy"); index >= 0 && !file.options.draft {
		return config{}, node, file.report(
			environment,
			node,
			positioned(node.Content[index], errLegacySection),
		)
	}

	if err := errors.Join(checkFields(node, reflect.TypeFor[config]())...); err != nil {
		return config{}, node, file.report(environment, node, err)
	}

	node, from, problems := applySecretDefaults(node)

	if err := errors.Join(problems...); err != nil {
		return config{}, node, file.report(environment, node, err)
	}

	var data config

	if err := node.Decode(&data); err != nil {
		return config{}, node, file.report(environment, node, err)
	}

	data.markSecretDefaults(from)

	return data, node, nil
}

// markSecretDefaults sets FromDefaults of the secrets that took settings
// from secretDefaults.
func (data *config) markSecretDefaults(from map[string][]string) {
	for name, taken := range from {
		if ref, found := data.Secrets[name]; found {
			ref.FromDefaults = taken
			data.Secrets[name] = ref
		}
	}
}

// validate checks data, the configuration of environment, whose problems
// name the environment label: empty for the base configuration and for
// an environment without overrides.
func (file File) validate(environment, label string, node *yaml.Node, data config) error {
	problems := []error{
		data.CloudRun.validate(),
		data.CloudRun.validateJobImages(data.Images),
		data.Compose.validate(),
		data.validateComposeEnvironment(environment),
		data.Bash.validate(),
		data.Zone.validate(),
		data.validateZone(),
		validateLinks(data.Links, data.Bash != nil),
		validateBranch(data.Branch),
		data.Promote.validate(environment, data.Branch, file.Environments(), data.Links),
		data.validateLegacyDatabases(),
		data.Kubernetes.validate(),
		validateSecrets(data.Secrets, data.SecretDefaults),
		validateDatabases(data.Databases, data.Secrets),
		data.Deployments.validate(),
		validateImages(data.Images),
		validateTasks(data.Tasks),
		data.Tools.validate(),
		data.Agents.validate(),
		data.validateReferences(),
		data.validateTaitoValues(),
	}

	for _, taskName := range slices.Sorted(maps.Keys(data.Tasks)) {
		problems = append(problems, data.Tasks[taskName].validateSecretRefs(taskName, data.Secrets))
	}

	problems = append(problems, validateTaskGraph(data.Tasks, func(name string) bool {
		task, plugin := file.tasks[name]

		// A plugin that is not fetched may have the task.
		return plugin && (label == "" || task.applies(environment)) ||
			len(file.unfetched) > 0 && strings.Contains(name, ".")
	})...)

	for _, qualified := range slices.Sorted(maps.Keys(file.tasks)) {
		task := file.tasks[qualified]

		if !task.applies(environment) {
			continue
		}

		if _, found := data.Tasks[qualified]; found {
			problem := fmt.Errorf("task %q conflicts with a task from plugin %s",
				qualified, task.manifest)
			problems = append(problems, entry(problem, "tasks", qualified))
		}

		if err := task.validateSecretRefs(qualified, data.Secrets); err != nil {
			for _, problem := range flatten(err) {
				problems = append(problems, fmt.Errorf("plugin %s: %w", task.manifest, problem))
			}
		}
	}

	for _, name := range slices.Sorted(maps.Keys(data.Deployments.Workflows)) {
		for index, step := range data.Deployments.Workflows[name] {
			if step.Task == "" {
				continue
			}

			_, local := data.Tasks[step.Task]
			task, plugin := file.tasks[step.Task]

			// The base configuration is no environment to run workflows in,
			// so plugins limited to environments are checked per environment
			// that sets its own.
			switch {
			case local || plugin && (label == "" || task.applies(environment)):
			case !plugin && len(file.unfetched) > 0 && strings.Contains(step.Task, "."):
				// A plugin that is not fetched may have the task.
			case plugin:
				problems = append(
					problems,
					entry(fmt.Errorf(
						"step %d refers to task %q of plugin %s, which is not enabled in %s (only in %s)",
						index+1,
						step.Task,
						task.plugin,
						environment,
						strings.Join(task.environments, ", "),
					), "deployments", "workflows", name),
				)
			default:
				problem := fmt.Errorf("step %d refers to unknown task %q", index+1, step.Task)
				problems = append(problems, entry(problem, "deployments", "workflows", name))
			}
		}
	}

	for _, alias := range slices.Sorted(maps.Keys(data.Databases)) {
		migrate := data.Databases[alias].Migrate

		for _, operation := range slices.Sorted(maps.Keys(migrate)) {
			_, local := data.Tasks[migrate[operation]]
			_, plugin := file.tasks[migrate[operation]]

			// A plugin that is not fetched may have the task.
			if local || plugin ||
				len(file.unfetched) > 0 && strings.Contains(migrate[operation], ".") {
				continue
			}

			problem := fmt.Errorf(
				"migrate.%s refers to unknown task %q",
				operation,
				migrate[operation],
			)
			problems = append(problems, entry(problem, "databases", alias))
		}
	}

	return file.report(label, node, errors.Join(problems...))
}

// validateEach checks the name and then the value of every entry, in name
// order, and locates each problem at the entry under path. kind names an
// entry in the message for an invalid name.
func validateEach[V any](
	entries map[string]V,
	kind string,
	path []string,
	check func(V, string) error,
) error {
	var problems []error

	for _, name := range slices.Sorted(maps.Keys(entries)) {
		err := fmt.Errorf("invalid %s name %q", kind, name)

		if ValidName(name) {
			err = check(entries[name], name)
		}

		problems = append(problems, entry(err, append(slices.Clone(path), name)...))
	}

	return errors.Join(problems...)
}

// ValidName reports whether name is safe to pass to a tool as one argument:
// it starts with a letter or digit and holds no whitespace or shell syntax.
// It does not check a provider's own naming rules.
func ValidName(name string) bool { return namePattern.MatchString(name) }

var dnsLabel = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)

// validDNSLabel reports whether name is an RFC 1123 label of at most limit
// characters, as Kubernetes namespaces and Helm release names must be.
func validDNSLabel(name string, limit int) bool {
	return len(name) <= limit && dnsLabel.MatchString(name)
}

func (task Task) Directory(projectDir string) string {
	return filepath.Join(projectDir, task.WorkingDirectory)
}

func validateTasks(tasks map[string]Task) error {
	return validateEach(tasks, "task", []string{"tasks"}, Task.validate)
}

func (task Task) validate(name string) error {
	service := task.Compose != nil && !task.Compose.Exec

	switch {
	case !task.Command.Empty() && len(task.Commands) > 0:
		return fmt.Errorf("task %q sets both command and commands; choose one", name)
	case task.Command.Empty() && len(task.Commands) == 0 && !service && len(task.Deps) == 0:
		return fmt.Errorf(
			"task %q needs a command, as a string or as a list with an executable as its first item",
			name,
		)
	case !task.Command.Empty():
		if err := task.Command.validate(); err != nil {
			return fmt.Errorf("task %q needs %w", name, err)
		}
	}

	if err := task.validateSteps(name); err != nil {
		return err
	}

	if compose := task.Compose; compose != nil {
		if task.Image != "" {
			return fmt.Errorf("task %q sets both image and compose; choose one", name)
		}

		if compose.Service == "" || strings.HasPrefix(compose.Service, "-") ||
			strings.ContainsFunc(
				compose.Service,
				isSpace,
			) || strings.ContainsRune(compose.Service, 0) {
			return fmt.Errorf("task %q needs a Compose service name in compose.service", name)
		}

		if compose.ProjectName != "" && !composeProjectName.MatchString(compose.ProjectName) {
			return fmt.Errorf("task %q has an invalid compose.projectName", name)
		}

		for _, file := range compose.Files {
			if !localPath(file) {
				return fmt.Errorf(
					"task %q needs Compose files relative to the project root, not %q",
					name,
					file,
				)
			}
		}
	}

	for _, file := range slices.Sorted(maps.Keys(task.SecretFiles)) {
		if !ValidName(file) || !ValidName(task.SecretFiles[file]) {
			return fmt.Errorf(
				"task %q needs a plain file name and a secret name in secretFiles entry %q",
				name,
				file,
			)
		}
	}

	if task.Image != "" && !validImageReference(task.Image) {
		return fmt.Errorf("task %q needs a Docker image reference without whitespace", name)
	}

	seen := make(map[string]bool, len(task.SecretEnv))

	for _, variable := range task.SecretEnv {
		if !environmentVariableName.MatchString(variable) {
			return fmt.Errorf("task %q has an invalid secretEnv name %q", name, variable)
		}

		if seen[variable] {
			return fmt.Errorf("task %q lists secretEnv name %q more than once", name, variable)
		}

		seen[variable] = true
	}

	for _, variable := range slices.Sorted(maps.Keys(task.SecretRefs)) {
		if !environmentVariableName.MatchString(variable) || !ValidName(task.SecretRefs[variable]) {
			return fmt.Errorf(
				"task %q needs a valid environment variable and secret alias in secretRefs entry %q",
				name,
				variable,
			)
		}

		if seen[variable] {
			return fmt.Errorf("task %q lists %s in both secretEnv and secretRefs", name, variable)
		}

		seen[variable] = true
	}

	// A secret must not replace a value that Taito gives the task, such as
	// TAITO_ENV or the connection settings of a database.
	for _, variable := range slices.Sorted(maps.Keys(seen)) {
		if strings.HasPrefix(strings.ToUpper(variable), TaitoPrefix) {
			return fmt.Errorf(
				"task %q: the variable %s of secretEnv or secretRefs starts with %s, "+
					"which is reserved for the values that Taito provides",
				name, variable, TaitoPrefix,
			)
		}
	}

	if task.WorkingDirectory != "" &&
		(!filepath.IsLocal(task.WorkingDirectory) || strings.ContainsRune(task.WorkingDirectory, 0)) {
		return fmt.Errorf("task %q needs a workingDirectory relative to the project root", name)
	}

	if !slices.Contains(TaskEffects, task.Effect) && task.Effect != "" {
		return fmt.Errorf("task %q: effect %q must be one of %s",
			name, task.Effect, strings.Join(TaskEffects, ", "))
	}

	return nil
}

// TaskEffects are the values of the effect of a task.
var TaskEffects = []string{"read", "local", "change", "destructive"}

func (task Task) validateSecretRefs(name string, secrets map[string]Secret) error {
	var problems []error

	for _, file := range slices.Sorted(maps.Keys(task.SecretFiles)) {
		alias := task.SecretFiles[file]

		if _, ok := secrets[alias]; !ok {
			problem := fmt.Errorf("task %q references unknown secret %q for the file %s",
				name, alias, file)
			problems = append(problems, entry(problem, "tasks", name, "secretFiles", file))
		}
	}

	for _, variable := range slices.Sorted(maps.Keys(task.SecretRefs)) {
		alias := task.SecretRefs[variable]

		if _, ok := secrets[alias]; !ok {
			problem := fmt.Errorf("task %q references unknown secret %q for %s",
				name, alias, variable)
			problems = append(problems, entry(problem, "tasks", name, "secretRefs", variable))
		}
	}

	return errors.Join(problems...)
}

// readDocument parses a single YAML document and returns its top node.
func readDocument(input io.Reader) (*yaml.Node, error) {
	decoder := yaml.NewDecoder(input)

	var document yaml.Node

	if err := decoder.Decode(&document); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, errors.New("the configuration is empty")
		}

		return nil, fmt.Errorf("read configuration: %w", err)
	}

	var extra yaml.Node

	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err != nil {
			return nil, fmt.Errorf("read configuration: %w", err)
		}

		return nil, errors.New("expected a single YAML document")
	}

	if err := checkDocument(&document, nil, 0); err != nil {
		return nil, err
	}

	expandMergeKeys(&document, map[*yaml.Node]bool{})

	return dereference(document.Content[0]), nil
}

// documentDepth is how deep a configuration may nest, aliases followed.
const documentDepth = 100

// checkDocument refuses what the readers of a document must not meet: an
// alias that contains itself, which they would follow without end, and a
// mapping with a key twice, of which a merge would silently keep the last.
// It runs on every document, before anything merges or reads it.
func checkDocument(node *yaml.Node, visiting []*yaml.Node, depth int) error {
	if node == nil {
		return nil
	}

	if depth > documentDepth {
		return positioned(
			node, fmt.Errorf("the configuration nests deeper than %d levels", documentDepth),
		)
	}

	if node.Kind == yaml.AliasNode {
		if slices.Contains(visiting, node.Alias) {
			return positioned(node, fmt.Errorf("the alias *%s contains itself", node.Value))
		}

		return checkDocument(node.Alias, visiting, depth+1)
	}

	if node.Kind == yaml.MappingNode {
		lines := map[string]int{}

		for index := 0; index+1 < len(node.Content); index += 2 {
			key := node.Content[index]

			if key.Kind != yaml.ScalarNode || key.Value == "<<" {
				continue
			}

			if first, found := lines[key.Value]; found {
				return positioned(
					key, fmt.Errorf("mapping key %q already defined at line %d", key.Value, first),
				)
			}

			lines[key.Value] = key.Line
		}
	}

	visiting = append(visiting, node)

	for _, child := range node.Content {
		if err := checkDocument(child, visiting, depth+1); err != nil {
			return err
		}
	}

	return nil
}

// Directory returns the nearest directory from dir up with a project
// configuration, or dir without one.
func Directory(dir string) (string, error) {
	config, err := Find(dir, ConfigName, LegacyConfigName)

	if err != nil || config == "" {
		return dir, err
	}

	return filepath.Dir(config), nil
}

func Find(dir string, names ...string) (string, error) {
	for {
		for _, name := range names {
			config := filepath.Join(dir, name)
			info, err := os.Stat(config)

			if err == nil && info.Mode().IsRegular() {
				return config, nil
			}

			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return "", fmt.Errorf("inspect project configuration: %w", err)
			}
		}

		parent := filepath.Dir(dir)

		if dir == parent {
			return "", nil
		}

		dir = parent
	}
}
