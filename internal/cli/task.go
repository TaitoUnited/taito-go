package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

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
		list.Tasks = append(
			list.Tasks,
			taskEntry{
				Name:        name,
				Description: task.Description,
				Image:       task.Image,
				Sources:     task.Sources,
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

				if task.Description == "" {
					table.Row(name)
				} else {
					table.Row(name, task.Description)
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

	report := taskReport{
		SchemaVersion: 1,
		ConfigPath:    plan.config.Path,
		Environment:   plan.config.Environment,
		Name:          plan.name,
		Directory:     plan.directory,
		Image:         plan.image,
		Arguments:     invocation,
		SecretEnv:     plan.secretEnv,
		SecretRefs:    plan.secretRefs,
		Variables:     plan.variableNames(),
	}

	return app.write(report, func(out io.Writer) error {
		text := newReport(out)
		text.line("# Configuration", report.ConfigPath)
		text.line("# Environment", report.Environment)
		text.line("# Task", report.Name)

		if len(report.Variables) > 0 {
			text.line("# Variables", strings.Join(report.Variables, ", "))
		}

		if len(report.SecretEnv) > 0 {
			text.line("# Secret env", strings.Join(report.SecretEnv, ", "))
		}

		for _, name := range sortedKeys(report.SecretRefs) {
			text.line("# Secret ref", name+" → "+report.SecretRefs[name])
		}

		if err := text.flush(); err != nil {
			return err
		}

		err := writePlanStep(out, plan.process(invocation))

		return err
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
}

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
// those that --env names.
func (plan taskPlan) process(invocation []string) process.Command {
	command := process.New(plan.directory, invocation...)
	command.Inherited = plan.projectVariables()

	if plan.image == "" {
		command.Environment = plan.taskVariables()
	}

	return command
}

func planTask(config project.Effective, args []string) (taskPlan, error) {
	name := args[0]
	task, found := config.Tasks[name]

	if disabled, ok := config.DisabledTasks[name]; ok && !found {
		return taskPlan{}, fmt.Errorf(
			"task %q is from plugin %s, which is not enabled in %s; it is enabled in %s",
			name,
			disabled.Plugin,
			config.Environment,
			strings.Join(disabled.Environments, ", "),
		)
	}

	if !found {
		return taskPlan{}, fmt.Errorf(
			"task %q is not defined in %s for %s",
			name,
			config.Path,
			config.Environment,
		)
	}

	command := append(slices.Clone(task.Command), args[1:]...)

	if task.Manifest != "" && extension.PluginRelative(command[0]) {
		// A relative command stays in the plugin directory, which may be
		// a fetched copy of the plugin, as the executables of manifests do.
		if extension.OutsidePlugin(command[0]) {
			return taskPlan{}, fmt.Errorf(
				"the command %q of task %q is outside the directory of its plugin; ./ paths are relative to %s",
				command[0],
				name,
				filepath.Dir(task.Manifest),
			)
		}

		command[0] = filepath.Join(filepath.Dir(task.Manifest), filepath.FromSlash(command[0]))

		if task.Image != "" {
			relative, err := filepath.Rel(config.Directory, command[0])

			if err != nil || !filepath.IsLocal(relative) {
				return taskPlan{}, fmt.Errorf(
					"executable for container task %q must be within the project",
					name,
				)
			}

			command[0] = path.Join("/project", filepath.ToSlash(relative))
		}
	}

	return taskPlan{
		name:       name,
		image:      task.Image,
		directory:  task.Directory(config.Directory),
		command:    command,
		secretEnv:  task.SecretEnv,
		secretRefs: task.SecretRefs,
		config:     config,
	}, nil
}

// execTask replaces taito with the task's process.
func (app *App) execTask(ctx context.Context, plan taskPlan) error {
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

	if err := os.Chdir(plan.directory); err != nil {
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
