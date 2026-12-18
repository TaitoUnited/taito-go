package cli

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/TaitoUnited/taito-go/internal/extension"
	"github.com/TaitoUnited/taito-go/internal/ops"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/ui"
)

// taskList is the JSON form of task list.
type taskList struct {
	SchemaVersion int         `json:"schemaVersion"`
	ConfigPath    string      `json:"configPath"`
	Environment   string      `json:"environment,omitempty"`
	Tasks         []taskEntry `json:"tasks"`
}

type taskEntry struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	// Image is the container image of a task that runs in a container.
	Image string `json:"image,omitempty"`
	// Sources tell where the task is defined.
	Sources []string `json:"sources,omitempty"`
	// Aliases are the other names of the task, and Requires the values
	// that it needs, as NAME or NAME=VALUE|VALUE.
	Aliases  []string `json:"aliases,omitempty"`
	Requires []string `json:"requires,omitempty"`
	// Effect is what running the task changes: the effect that it
	// declares, or change.
	Effect string `json:"effect"`
}

// requirementNames are the values that a task requires, each as NAME, or
// as NAME=VALUE|VALUE when it lists its values.
func requirementNames(task project.Task) []string {
	var names []string

	for _, requirement := range task.Requires {
		name := requirement.Name

		if len(requirement.Values) > 0 {
			name += "=" + strings.Join(requirement.Values, "|")
		}

		names = append(names, name)
	}

	return names
}

func (app *App) listTasks(config project.Effective) error {
	list := taskList{
		SchemaVersion: 1,
		ConfigPath:    config.Path,
		Environment:   config.Environment,
		Tasks:         []taskEntry{},
	}

	for _, name := range sortedKeys(config.Tasks) {
		task := config.Tasks[name]

		// An alias is listed with its task, and an internal task is run by
		// other tasks only.
		if task.AliasOf != "" || task.Internal {
			continue
		}

		list.Tasks = append(
			list.Tasks,
			taskEntry{
				Name:        name,
				Description: task.Description,
				Image:       task.Image,
				Sources:     task.Sources,
				Aliases:     task.Aliases,
				Requires:    requirementNames(task.Task),
				Effect:      cmp.Or(task.Effect, effectChange),
			},
		)
	}

	// A terminal tells why the list is empty; a pipe gets nothing.
	if len(list.Tasks) == 0 && !app.jsonOutput() && ui.Terminal(app.Stdout) {
		writeNote(app.Stderr, ui.Muted, "no tasks in %s", filepath.Base(config.Path))
	}

	return app.write(list, func(out io.Writer) error {
		if ui.Terminal(out) {
			table := &ui.Table{}

			for _, task := range list.Tasks {
				name := ui.Muted.Render(ui.Bullet()) + " " + ui.Accent.Render(task.Name)

				description := task.Description

				if len(task.Requires) > 0 {
					description = strings.TrimSpace(
						description + " " + ui.Muted.Render(strings.Join(task.Requires, " ")),
					)
				}

				if len(task.Aliases) > 0 {
					description = strings.TrimSpace(description + " " + ui.Muted.Render(
						"(also "+strings.Join(task.Aliases, ", ")+")",
					))
				}

				if description == "" {
					table.Row(name)
				} else {
					table.Row(name, description)
				}
			}

			return ui.Write(out, table)
		}

		var text strings.Builder

		for _, task := range list.Tasks {
			text.WriteString(task.Name)

			if task.Description != "" {
				text.WriteString("\t" + task.Description)
			}

			text.WriteString("\n")
		}

		_, err := io.WriteString(out, text.String())

		return err
	})
}

func (app *App) writeTaskPlan(plan taskPlan) error {
	if plan.compound {
		return app.writeCompoundPlan(plan)
	}

	invocation, err := plan.invocation(false)

	if err != nil {
		return err
	}

	// The plan reads no secret, but fails like the task would.
	for _, name := range sortedKeys(plan.secretRefs) {
		if err := ops.CheckSecret(plan.config, plan.secretRefs[name]); err != nil {
			return fmt.Errorf("resolve %s for task %q: %w", name, plan.name, err)
		}
	}

	for _, name := range sortedKeys(plan.secretFiles) {
		if err := ops.CheckSecret(plan.config, plan.secretFiles[name]); err != nil {
			return fmt.Errorf("resolve the file %s for task %q: %w", name, plan.name, err)
		}
	}

	report := taskReport{
		SchemaVersion: 1,
		ConfigPath:    plan.config.Path,
		Environment:   plan.config.Environment,
		Name:          plan.name,
		Directory:     plan.directory,
		Image:         plan.image,
		Arguments:     invocation,
		SecretEnv:     append(slices.Clone(plan.secretEnv), plan.secretNames...),
		SecretRefs:    plan.secretRefs,
		Variables:     plan.variableNames(),
		SecretFiles:   plan.secretFiles,
		Proxy:         plan.proxy,
	}

	if plan.compose != nil {
		report.Service = plan.compose.Service
	}

	return app.write(report, func(out io.Writer) error {
		text := newPlanHeader(out)
		text.line("# Configuration", report.ConfigPath)
		text.line("# Environment", report.Environment)
		text.line("# Task", report.Name)

		if len(report.Variables) > 0 {
			text.line("# Variables", strings.Join(report.Variables, ", "))
		}

		if report.Service != "" {
			text.line("# Compose service", report.Service)
		}

		if report.Proxy != "" {
			text.line("# Proxy", report.Proxy)
		}

		for _, name := range sortedKeys(report.SecretFiles) {
			text.line(
				"# Secret file",
				"$"+project.SecretFilesVariable+"/"+name+" ← "+report.SecretFiles[name],
			)
		}

		if len(report.SecretEnv) > 0 {
			text.line("# Secret env", strings.Join(report.SecretEnv, ", "))
		}

		for _, name := range sortedKeys(report.SecretRefs) {
			text.line("# Secret ref", name+" → "+report.SecretRefs[name])
		}

		return text.step(plan.process(invocation))
	})
}

type taskReport struct {
	SchemaVersion int               `json:"schemaVersion"`
	ConfigPath    string            `json:"configPath"`
	Environment   string            `json:"environment,omitempty"`
	Name          string            `json:"name"`
	Directory     string            `json:"directory"`
	Image         string            `json:"image,omitempty"`
	Arguments     []string          `json:"arguments"`
	SecretEnv     []string          `json:"secretEnv,omitempty"`
	SecretRefs    map[string]string `json:"secretRefs,omitempty"`
	// Variables names the variables of taito.yaml and the TAITO_* values
	// that the task gets, other than TAITO_ENV and TAITO_PROJECT, which
	// the plan prints.
	Variables []string `json:"variables,omitempty"`
	// SecretFiles are the files of secretFiles, by name, with the secret
	// of each.
	SecretFiles map[string]string `json:"secretFiles,omitempty"`
	// Service is the Compose service of a task that runs in one.
	Service string `json:"service,omitempty"`
	// Proxy tells whether the command starts the proxy of a database for
	// the task, as in the plans of the database commands.
	Proxy string `json:"proxy,omitempty"`
	// Steps are the commands of a task with several, in the order in
	// which they run, and Confirm the questions that are asked first.
	Steps   []taskStepReport `json:"steps,omitempty"`
	Confirm []string         `json:"confirm,omitempty"`
}

// taskPlan is a task invocation in the configuration it was planned for.
type taskPlan struct {
	name       string
	image      string
	directory  string
	command    []string
	secretEnv  []string
	secretRefs map[string]string
	config     project.Effective
	// imageTag is the --image-tag of the workflow that runs the task, which
	// the task gets in TAITO_IMAGE_TAG.
	imageTag string
	// compose is the Compose service that the task runs in, and
	// composeVariables what Docker Compose gets for its files.
	compose          *project.TaskCompose
	composeVariables ops.ComposeVariables
	// composeAdditions is what compose.services adds to the Compose
	// project of the environment, for a task that runs in it rather than
	// in files of its own.
	composeAdditions *ops.ComposeAdditions
	// secretFiles maps file names to secrets, and secretDirectory is the
	// directory that holds them once the task is prepared.
	secretFiles     map[string]string
	secretDirectory string
	// variables are NAME=VALUE entries that the caller gives the task, such
	// as the connection settings of a database, secrets those that are
	// never printed, and secretNames the names of secrets for a plan.
	variables   []string
	secrets     []string
	secretNames []string
	// proxy is the proxy note of a plan.
	proxy string
	// task is the task of the plan. A compound task has steps, which
	// compileTask reads, and arguments are the arguments for them, given
	// the NAME=value arguments that set a required value, and confirm asks
	// its question.
	task project.ResolvedTask
	// env are the NAME=VALUE entries of env of the task and its step, and
	// of the NAME=value arguments.
	env       []string
	compound  bool
	arguments []string
	given     []string
	confirm   func(question string) error
}

// secretFilesMount is where a container task finds its secretFiles.
const secretFilesMount = "/run/secrets/taito"

// secretFilesPlaceholder stands for the directory of secretFiles in a
// plan, which creates none.
const secretFilesPlaceholder = "TEMPORARY_DIRECTORY"

// taskEnvironmentVariable is the variable that tells a task the selected
// environment: local without --env. taskProjectVariable tells it the name
// of the project, when taito.yaml sets one. Plans print these two; the
// other TAITO_* values and the variables section are listed by name.
const (
	taskEnvironmentVariable = project.TaitoEnv
	taskProjectVariable     = project.TaitoProject
)

// taskVariables are the NAME=VALUE entries that tell the task the selected
// environment and the name of the project.
func (plan taskPlan) taskVariables() []string {
	variables := []string{taskEnvironmentVariable + "=" + plan.config.Environment}

	if plan.config.Name != "" {
		variables = append(variables, taskProjectVariable+"="+plan.config.Name)
	}

	variables = append(variables, plan.variables...)
	variables = append(variables, plan.env...)

	if len(plan.secretFiles) > 0 {
		directory := cmp.Or(plan.secretDirectory, secretFilesPlaceholder)

		if plan.image != "" {
			directory = secretFilesMount
		}

		variables = append(variables, project.SecretFilesVariable+"="+directory)
	}

	return variables
}

// projectVariables are the NAME=VALUE entries of the variables section and
// of the TAITO_* values that taskVariables does not hold, sorted by name.
func (plan taskPlan) projectVariables() []string {
	return slices.DeleteFunc(
		ops.ProjectEnvironment(plan.config, plan.imageTag),
		func(entry string) bool {
			name, _, _ := strings.Cut(entry, "=")
			return name == taskEnvironmentVariable || name == taskProjectVariable
		},
	)
}

// variableNames are the names of the entries of projectVariables.
func (plan taskPlan) variableNames() []string {
	entries := plan.projectVariables()
	names := make([]string, len(entries))

	for index, entry := range entries {
		names[index], _, _ = strings.Cut(entry, "=")
	}

	return names
}

// process returns the command that runs invocation as a step. A container
// task gets the selected environment through its docker arguments, and
// the other variables through the environment of docker, which passes on
// those that --env names, as it does the secrets of the caller. A Compose
// task gets them through Docker Compose, which also reads the variables
// of its files.
func (plan taskPlan) process(invocation []string) process.Command {
	command := process.New(plan.directory, invocation...)
	command.Inherited = plan.projectVariables()
	command.Secrets = slices.Clone(plan.secrets)

	if plan.image == "" {
		command.Environment = plan.taskVariables()
	}

	if plan.compose != nil {
		command.Label = "docker compose " + map[bool]string{false: "run", true: "exec"}[plan.compose.Exec]
		command.Environment = append(
			slices.Clone(plan.composeVariables.Shown),
			command.Environment...)
		command.Inherited = plan.composeVariables.Inherited

		if additions := plan.composeAdditions; additions != nil {
			command.Files = []process.File{additions.File}

			// A new container gets its secrets; exec uses the one that runs.
			if !plan.compose.Exec {
				command.SecretRefs = slices.Clone(additions.SecretRefs)
			}
		}
	}

	return command
}

// replaces reports whether taito can replace itself with the task: the
// task leaves nothing for taito to clean up, runs no Docker Compose, which
// taito gives variables that are not printed, and gets no secret, which
// taito removes from what the task writes to stderr.
func (plan taskPlan) replaces() bool {
	return !plan.compound && len(plan.env) == 0 &&
		plan.compose == nil && len(plan.secretFiles) == 0 && len(plan.variables) == 0 &&
		len(plan.secrets) == 0 && len(plan.secretEnv) == 0 && len(plan.secretRefs) == 0
}

// taskFor is planTask with what the App adds: the variables that Docker
// Compose gets for a task that runs in a service.
func (app *App) taskFor(config project.Effective, args []string) (taskPlan, error) {
	return planTask(config, args)
}

// findTask returns the task of name in the configuration, and its own
// name when name is an alias.
func findTask(config project.Effective, name string) (project.ResolvedTask, string, error) {
	task, found := config.Tasks[name]

	if disabled, ok := config.DisabledTasks[name]; ok && !found {
		return task, name, fmt.Errorf(
			"task %q is from plugin %s, which is not enabled in %s; it is enabled in %s",
			name,
			disabled.Plugin,
			config.Environment,
			strings.Join(disabled.Environments, ", "),
		)
	}

	if !found {
		return task, name, fmt.Errorf(
			"task %q is not defined in %s for %s",
			name,
			config.Path,
			config.Environment,
		)
	}

	if task.AliasOf != "" {
		name = task.AliasOf
	}

	return task, name, nil
}

// positional finds a reference to the arguments in a shell command, such
// as "$@" or $1.
var positional = regexp.MustCompile(`\$(?:[@*1-9]|\{[@*1-9][^}]*\})`)

// taskCommand returns the words that run a command of task name with
// args: a list as it is, with the arguments after it, and a string in a
// shell, which gets the arguments as "$@" at the end of the string unless
// the string says where they go.
func taskCommand(
	config project.Effective,
	name string,
	task project.ResolvedTask,
	command project.Command,
	args []string,
) ([]string, error) {
	if command.Shell != "" {
		script := command.Shell

		if len(args) > 0 && !positional.MatchString(script) {
			script += ` "$@"`
		}

		if len(args) == 0 {
			return []string{"sh", "-c", script}, nil
		}

		return append([]string{"sh", "-c", script, name}, args...), nil
	}

	words := append(slices.Clone(command.Args), args...)

	if len(words) == 0 || task.Manifest == "" || !extension.PluginRelative(words[0]) {
		return words, nil
	}

	// A relative command stays in the plugin directory, which may be a
	// fetched copy of the plugin, as the executables of manifests do.
	if extension.OutsidePlugin(words[0]) {
		return nil, fmt.Errorf(
			"the command %q of task %q is outside the directory of its plugin; ./ paths are relative to %s",
			words[0],
			name,
			filepath.Dir(task.Manifest),
		)
	}

	words[0] = filepath.Join(filepath.Dir(task.Manifest), filepath.FromSlash(words[0]))

	if task.Image != "" {
		relative, err := filepath.Rel(config.Directory, words[0])

		if err != nil || !filepath.IsLocal(relative) {
			return nil, fmt.Errorf(
				"executable for container task %q must be within the project",
				name,
			)
		}

		words[0] = path.Join("/project", filepath.ToSlash(relative))
	}

	return words, nil
}

// commandPlan is the plan of one command of task name.
func commandPlan(
	config project.Effective,
	name string,
	task project.ResolvedTask,
	command project.Command,
	args []string,
) (taskPlan, error) {
	words, err := taskCommand(config, name, task, command, args)

	if err != nil {
		return taskPlan{}, err
	}

	plan := taskPlan{
		name:        name,
		image:       task.Image,
		directory:   task.Directory(config.Directory),
		command:     words,
		secretEnv:   task.SecretEnv,
		secretRefs:  task.SecretRefs,
		secretFiles: task.SecretFiles,
		compose:     task.Compose,
		config:      config,
		task:        task,
	}

	if plan.compose != nil {
		plan.composeVariables = ops.ComposeEnvironment(config)

		if len(plan.compose.Files) == 0 {
			if plan.composeAdditions, err = ops.ComposeGenerated(config); err != nil {
				return taskPlan{}, fmt.Errorf("task %q: %w", name, err)
			}
		}
	}

	// A variable of taito.yaml would replace the value that the caller
	// gives the task: the task would run with another value than the one
	// that it declares it needs.
	for _, secret := range plan.secretEnv {
		if slices.Contains(plan.variableNames(), secret) {
			return taskPlan{}, fmt.Errorf(
				"task %q: %s is in secretEnv, which the caller sets, and is also a variable "+
					"that taito.yaml gives the task; rename one of them",
				name, secret,
			)
		}
	}

	return plan, nil
}

// assignments takes the NAME=value arguments that come before the other
// arguments and set a value that the task requires.
func assignments(task project.Task, args []string) (values, rest []string) {
	for len(args) > 0 {
		name, _, assigned := strings.Cut(args[0], "=")

		if !assigned || !slices.ContainsFunc(task.Requires, func(r project.Requirement) bool {
			return r.Name == name
		}) {
			break
		}

		values, args = append(values, args[0]), args[1:]
	}

	return values, args
}

// required checks the values that task name requires: env are the
// NAME=value entries that the task gets, the last of a name first, and the
// environment of taito has the others.
func required(name string, task project.Task, env []string) error {
	for _, requirement := range task.Requires {
		value, found := os.LookupEnv(requirement.Name)

		for _, entry := range env {
			if key, given, _ := strings.Cut(entry, "="); key == requirement.Name {
				value, found = given, true
			}
		}

		switch {
		case !found:
			return fmt.Errorf(
				"task %q requires %s: pass %s=VALUE before the other arguments, or set it in the environment%s",
				name,
				requirement.Name,
				requirement.Name,
				allowedValues(requirement),
			)
		case len(requirement.Values) > 0 && !slices.Contains(requirement.Values, value):
			return fmt.Errorf(
				"task %q: %s is %q%s",
				name, requirement.Name, value, allowedValues(requirement),
			)
		}
	}

	return nil
}

func allowedValues(requirement project.Requirement) string {
	if len(requirement.Values) == 0 {
		return ""
	}

	return "; the values are " + strings.Join(requirement.Values, ", ")
}

// envEntries are the NAME=value entries of env, by name.
func envEntries(env map[string]string) []string {
	entries := make([]string, 0, len(env))

	for _, name := range sortedKeys(env) {
		entries = append(entries, name+"="+env[name])
	}

	return entries
}

// planTask plans the task that args names, with the arguments after its
// name. The plan of a task with one command holds the command; that of a
// compound task holds what its steps share, and compileTask reads them.
func planTask(config project.Effective, args []string) (taskPlan, error) {
	task, name, err := findTask(config, args[0])

	if err != nil {
		return taskPlan{}, err
	}

	if task.Internal {
		return taskPlan{}, fmt.Errorf(
			"task %q is internal: other tasks run it, and it does not run by name", name,
		)
	}

	given, rest := assignments(task.Task, args[1:])

	if err := required(name, task.Task, given); err != nil {
		return taskPlan{}, err
	}

	command := task.Command

	if task.Compound() {
		command = project.Command{}
	}

	plan, err := commandPlan(config, name, task, command, rest)

	if err != nil {
		return taskPlan{}, err
	}

	plan.compound = task.Compound()
	plan.arguments = rest
	plan.given = given
	plan.env = append(envEntries(task.Env), given...)

	return plan, nil
}

// prepareTask makes the task ready to run as a step: it checks the
// variables of secretEnv, reads the secrets of secretRefs, and writes the
// files of secretFiles to a new directory that only the user can read. It
// returns the command of the task, and a function that removes the
// directory, to call once the task has ended.
func (app *App) prepareTask(
	ctx context.Context,
	plan taskPlan,
	tty bool,
) (process.Command, func(), error) {
	cleanup := func() {}

	if err := plan.checkEnvironment(); err != nil {
		return process.Command{}, cleanup, err
	}

	secrets, err := app.resolveTaskSecrets(ctx, plan)

	if err != nil {
		return process.Command{}, cleanup, err
	}

	if len(plan.secretFiles) > 0 {
		// MkdirTemp gives the directory mode 0700.
		directory, err := os.MkdirTemp("", "taito-secrets-")

		if err != nil {
			return process.Command{}, cleanup, fmt.Errorf(
				"create the directory of the secret files of task %q: %w",
				plan.name,
				err,
			)
		}

		cleanup = func() {
			if err := os.RemoveAll(directory); err != nil {
				writeNote(app.Stderr, ui.Warn,
					"could not remove the secret files of task %q in %s: %v; remove the directory",
					plan.name, directory, err)
			}
		}

		// Docker Desktop shares the real path, not a link to it, such as
		// /var on macOS.
		if resolved, err := filepath.EvalSymlinks(directory); err == nil {
			directory = resolved
		}

		plan.secretDirectory = directory

		if _, err := app.writeSecretFiles(
			ctx,
			plan.config,
			directory,
			plan.secretFiles,
			false,
			false,
		); err != nil {
			return process.Command{}, cleanup, fmt.Errorf(
				"write the secret files of task %q: %w",
				plan.name,
				err,
			)
		}
	}

	invocation, err := plan.invocation(tty)

	if err != nil {
		return process.Command{}, cleanup, err
	}

	command := plan.process(invocation)

	// The Compose file of compose.services, and the secrets that it reads.
	if len(command.Files) > 0 {
		written, err := process.WriteFiles(command.Files)
		previous := cleanup
		cleanup = func() { process.RemoveFiles(written); previous() }

		if err != nil {
			return process.Command{}, cleanup, err
		}

		command.Files = nil
	}

	if err := app.resolveSecretRefs(ctx, plan.config, &command); err != nil {
		return process.Command{}, cleanup, err
	}

	for _, name := range sortedKeys(secrets) {
		command.Secrets = append(command.Secrets, name+"="+secrets[name])
	}

	// The variables of secretEnv are secrets that the caller set: the task
	// has them already, and as Secrets they are removed from what it
	// writes to stderr, like the secrets that taito read.
	for _, name := range plan.secretEnv {
		if _, read := secrets[name]; !read {
			command.Secrets = append(command.Secrets, name+"="+os.Getenv(name))
		}
	}

	return command, cleanup, nil
}

// runTask runs the task as a child of taito, which removes its secret
// files when it ends, also when taito is interrupted. The error is the
// exit status of the task.
func (app *App) runTask(ctx context.Context, plan taskPlan) error {
	if plan.compound {
		return app.runCompound(ctx, plan)
	}

	command, cleanup, err := app.prepareTask(ctx, plan, process.Interactive(app.Stdout))

	defer cleanup()

	if err != nil {
		return err
	}

	return process.StatusOf(process.Use(app.Runner).Run(ctx, command, app.streams()))
}

// taskConfirmation returns what asks the confirm question of a task for
// cmd: nothing with yes, and otherwise the person at the terminal.
func (app *App) taskConfirmation(cmd *cobra.Command, yes bool) func(string) error {
	return func(text string) error {
		if yes {
			return nil
		}

		agreed, err := app.ask(cmd, question{text: text, terminal: true})

		if err == nil && !agreed {
			err = errCancelled
		}

		return err
	}
}

// execTask replaces taito with the task's process, or runs the task as a
// child when taito has something to do after it: something to remove, see
// replaces, or the hooks of plugins.
func (app *App) execTask(ctx context.Context, plan taskPlan) error {
	// The hooks of plugins run around a child, never around a process
	// that has taken the place of taito.
	// The error of a task that failed is printed as JSON by taito, which
	// then has to be there.
	if !plan.replaces() || app.hooks.any() || jsonErrors(app, app.args, os.Getenv) {
		return app.runTask(ctx, plan)
	}

	if err := plan.checkEnvironment(); err != nil {
		return err
	}

	command, err := plan.invocation(process.Interactive(app.Stdout))

	if err != nil {
		return err
	}

	secrets, err := app.resolveTaskSecrets(ctx, plan)

	if err != nil {
		return err
	}

	if err := changeDirectory(plan.directory); err != nil {
		return fmt.Errorf("set working directory for task %q: %w", plan.name, err)
	}

	program, err := exec.LookPath(command[0])

	if err != nil {
		return fmt.Errorf("find executable for task %q: %w", plan.name, err)
	}

	// The runner traces the other commands; this one replaces taito.
	if app.verbose || process.Verbose() {
		_, _ = fmt.Fprintln(app.Stderr, "+", plan.trace(command, secrets).String())
	}

	if err := execProcess(program, command, plan.environment(secrets)); err != nil {
		return fmt.Errorf("start task %q: %w", plan.name, err)
	}

	return nil
}

// execProcess replaces taito with a program; tests replace it.
var execProcess = syscall.Exec

// changeDirectory moves taito to the directory of the task that replaces
// it; tests replace it.
var changeDirectory = os.Chdir

// trace returns the command that a verbose trace prints for the task: the
// variables that taito sets, with the values of the secrets as ***.
func (plan taskPlan) trace(invocation []string, secrets map[string]string) process.Command {
	command := process.New(plan.directory, invocation...)
	command.Environment = plan.taskVariables()
	command.Inherited = plan.projectVariables()

	for _, name := range sortedKeys(secrets) {
		command.Secrets = append(command.Secrets, name+"="+secrets[name])
	}

	return command
}

func (plan taskPlan) checkEnvironment() error {
	for _, name := range plan.secretEnv {
		if _, found := os.LookupEnv(name); !found {
			return fmt.Errorf("task %q requires environment variable %s", plan.name, name)
		}
	}

	return nil
}

// resolveTaskSecrets reads the secrets that the task's secretRefs name,
// reading each secret once.
func (app *App) resolveTaskSecrets(ctx context.Context, plan taskPlan) (map[string]string, error) {
	resolved := make(map[string]string, len(plan.secretRefs))
	byAlias := make(map[string]string, len(plan.secretRefs))

	for _, name := range sortedKeys(plan.secretRefs) {
		alias := plan.secretRefs[name]
		value, found := byAlias[alias]

		if !found {
			var err error

			value, err = app.providers().SecretVariable(ctx, plan.config, alias)

			if err != nil {
				return nil, fmt.Errorf("resolve %s for task %q: %w", name, plan.name, err)
			}

			byAlias[alias] = value
		}

		resolved[name] = value
	}

	return resolved, nil
}

func (plan taskPlan) environment(resolved map[string]string) []string {
	// What taito.yaml gives the task wins over the environment of taito,
	// and a secret of the task over both.
	variables := slices.Concat(plan.projectVariables(), plan.taskVariables())
	set := map[string]bool{"PWD": true}

	for _, variable := range variables {
		name, _, _ := strings.Cut(variable, "=")
		set[name] = true
	}

	base := os.Environ()
	environment := make([]string, 0, len(base)+len(variables)+len(resolved)+1)

	for _, entry := range base {
		name, _, _ := strings.Cut(entry, "=")

		if _, replaced := resolved[name]; !replaced && !set[name] {
			environment = append(environment, entry)
		}
	}

	if _, replaced := resolved["PWD"]; !replaced {
		environment = append(environment, "PWD="+plan.directory)
	}

	for _, variable := range variables {
		name, _, _ := strings.Cut(variable, "=")

		if _, replaced := resolved[name]; !replaced {
			environment = append(environment, variable)
		}
	}

	for _, name := range sortedKeys(resolved) {
		environment = append(environment, name+"="+resolved[name])
	}

	return environment
}
