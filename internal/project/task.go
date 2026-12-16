package project

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// Command is a command of a task: a string, which a shell runs, or a list
// of an executable and its arguments, which runs without a shell.
type Command struct {
	// Shell is the command as a string, such as `npm run lint && npm run
	// typecheck`. It runs with `sh -c`, so pipes, `&&` and `$NAME` work.
	Shell string `yaml:"-"`
	// Args is the command as a list, such as `[npm, run, lint]`.
	Args []string `yaml:"-"`
}

// ShellCommand returns the command of a string.
func ShellCommand(script string) Command { return Command{Shell: script} }

// ListCommand returns the command of an executable and its arguments.
func ListCommand(args ...string) Command { return Command{Args: args} }

// Empty tells whether no command is set.
func (command Command) Empty() bool { return command.Shell == "" && len(command.Args) == 0 }

// String is the command as a person would type it.
func (command Command) String() string {
	if command.Shell != "" {
		return command.Shell
	}

	return strings.Join(command.Args, " ")
}

// UnmarshalYAML accepts a string or a list of strings.
func (command *Command) UnmarshalYAML(node *yaml.Node) error {
	switch node.Kind {
	case yaml.ScalarNode:
		if node.ShortTag() != "!!str" {
			return positioned(node, errors.New("a command is a string or a list of strings"))
		}

		command.Shell = node.Value
	case yaml.SequenceNode:
		return node.Decode(&command.Args)
	default:
		return positioned(node, errors.New("a command is a string or a list of strings"))
	}

	return nil
}

// MarshalYAML writes the command as it was given.
func (command Command) MarshalYAML() (any, error) {
	if command.Shell != "" {
		return command.Shell, nil
	}

	return command.Args, nil
}

func (command Command) validate() error {
	switch {
	case command.Shell != "" && strings.TrimSpace(command.Shell) == "":
		return errors.New("a command that is not empty")
	case command.Shell != "" && strings.ContainsRune(command.Shell, 0):
		return errors.New("a command without a null byte")
	case command.Shell != "":
		return nil
	case len(command.Args) == 0 || strings.TrimSpace(command.Args[0]) == "":
		return errors.New("a command with an executable as its first item")
	}

	for _, arg := range command.Args {
		if strings.ContainsRune(arg, 0) {
			return errors.New("a command without a null byte in its items")
		}
	}

	return nil
}

// Action is one thing that a step runs: a command or another task.
type Action struct {
	// Command is the command of the step, as a string or a list, like
	// `command` of a task.
	Command Command `yaml:"command,omitempty"`
	// Task is the name of another task to run in place of a command.
	Task string `yaml:"task,omitempty" schema:"pattern=taskReference"`
	// For runs the step once for each item of the list. The item is
	// `${ITEM}` in `task`, `workingDirectory`, the values of `env` and a
	// command given as a list, and the environment variable `ITEM` of the
	// command.
	For []string `yaml:"for,omitempty" schema:"minItems=1"`
	// Env sets environment variables for the step, over those of the
	// task. A task that the step runs with `task` gets them too.
	Env map[string]string `yaml:"env,omitempty" schema:"keys=variable"`
	// WorkingDirectory is where the step runs, relative to the project
	// root.
	WorkingDirectory string `yaml:"workingDirectory,omitempty" default:"that of the task"`
	// If is a shell command that decides whether the step runs: the step
	// is skipped when it fails.
	If string `yaml:"if,omitempty"`
	// Platforms limits the step to these operating systems; it is skipped
	// on the others.
	Platforms []string `yaml:"platforms,omitempty" schema:"items=platform,unique"`
	// IgnoreError lets the task go on when the step fails.
	IgnoreError bool `yaml:"ignoreError,omitempty"`
	// Timeout stops the step, and fails it, after this time, such as `90s`
	// or `10m`.
	Timeout string `yaml:"timeout,omitempty" schema:"pattern=duration"`
}

// UnmarshalYAML accepts a command, as a string or a list, or a mapping.
func (action *Action) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.MappingNode {
		return action.Command.UnmarshalYAML(node)
	}

	type plain Action

	return node.Decode((*plain)(action))
}

// Step is a step of the commands of a task: a command, another task, or
// steps that run at the same time.
type Step struct {
	// Command is the command of the step, as a string or a list, like
	// `command` of a task.
	Command Command `yaml:"command,omitempty"`
	// Task is the name of another task to run in place of a command.
	Task string `yaml:"task,omitempty" schema:"pattern=taskReference"`
	// Parallel are commands and tasks that run at the same time, each
	// written like a step. The step ends when all of them have ended, and
	// fails when one of them failed. The output of each is prefixed with
	// its name.
	Parallel []Action `yaml:"parallel,omitempty" schema:"minItems=1"`
	// FailFast stops the others of `parallel` when one of them fails.
	FailFast bool `yaml:"failFast,omitempty"`
	// For runs the step once for each item of the list. The item is
	// `${ITEM}` in `task`, `workingDirectory`, the values of `env` and a
	// command given as a list, and the environment variable `ITEM` of the
	// command.
	For []string `yaml:"for,omitempty" schema:"minItems=1"`
	// Env sets environment variables for the step, over those of the
	// task. A task that the step runs with `task` gets them too.
	Env map[string]string `yaml:"env,omitempty" schema:"keys=variable"`
	// WorkingDirectory is where the step runs, relative to the project
	// root.
	WorkingDirectory string `yaml:"workingDirectory,omitempty" default:"that of the task"`
	// If is a shell command that decides whether the step runs: the step
	// is skipped when it fails.
	If string `yaml:"if,omitempty"`
	// Platforms limits the step to these operating systems; it is skipped
	// on the others.
	Platforms []string `yaml:"platforms,omitempty" schema:"items=platform,unique"`
	// IgnoreError lets the task go on when the step fails.
	IgnoreError bool `yaml:"ignoreError,omitempty"`
	// Timeout stops the step, and fails it, after this time, such as `90s`
	// or `10m`.
	Timeout string `yaml:"timeout,omitempty" schema:"pattern=duration"`
}

// UnmarshalYAML accepts a command, as a string or a list, or a mapping.
func (step *Step) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.MappingNode {
		return step.Command.UnmarshalYAML(node)
	}

	type plain Step

	return node.Decode((*plain)(step))
}

// Action returns what the step runs, for a step without parallel.
func (step Step) Action() Action {
	return Action{
		Command: step.Command, Task: step.Task, For: step.For, Env: step.Env,
		WorkingDirectory: step.WorkingDirectory, If: step.If, Platforms: step.Platforms,
		IgnoreError: step.IgnoreError, Timeout: step.Timeout,
	}
}

// Requirement is an environment variable that a task needs.
type Requirement struct {
	// Name is the name of the environment variable.
	Name string `yaml:"name" schema:"required,short,pattern=variable"`
	// Values are the values that the variable may have.
	Values []string `yaml:"values,omitempty" schema:"minItems=1,unique"`
}

// UnmarshalYAML accepts a name or a mapping.
func (requirement *Requirement) UnmarshalYAML(node *yaml.Node) error {
	switch node.Kind {
	case yaml.ScalarNode:
		return node.Decode(&requirement.Name)
	case yaml.MappingNode:
		type plain Requirement

		return node.Decode((*plain)(requirement))
	default:
		return positioned(
			node,
			errors.New("a required value is a name or a mapping with name and values"),
		)
	}
}

// Precondition is a check that must pass before a task runs: a command,
// or a mapping with the command and the message of a failure.
type Precondition struct {
	// Command is the check, as a string or a list, like `command` of a
	// task. The task does not start when it fails.
	Command Command `yaml:"command" schema:"required"`
	// Message is printed when the check fails.
	Message string `yaml:"message,omitempty"`
}

var (
	// taskReference is the name of a task that a step runs, which may hold
	// the item of for.
	taskReference = regexp.MustCompile(`^(?:[A-Za-z0-9._-]|\$\{ITEM\})+$`)
	taskPlatform  = regexp.MustCompile(`^(?:darwin|linux|windows)$`)
	taskDuration  = regexp.MustCompile(`^(?:[0-9]+(?:\.[0-9]+)?(?:ms|s|m|h))+$`)
)

// UnmarshalYAML accepts a command, as a string or a list, or a mapping.
func (precondition *Precondition) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.MappingNode {
		return precondition.Command.UnmarshalYAML(node)
	}

	type plain Precondition

	return node.Decode((*plain)(precondition))
}

// TaskPlatforms are the operating systems that a step can be limited to.
var TaskPlatforms = []string{"darwin", "linux", "windows"}

// Compound tells whether the task is more than one command: it has steps,
// other tasks to run first, checks, a question or cleanup.
func (task Task) Compound() bool {
	return len(task.Commands) > 0 || len(task.Deps) > 0 || len(task.Preconditions) > 0 ||
		len(task.Finally) > 0 || task.Confirm != ""
}

// Steps returns the steps of the task: its commands, or its one command.
func (task Task) Steps() []Step {
	if len(task.Commands) > 0 || task.Command.Empty() {
		return task.Commands
	}

	return []Step{{Command: task.Command}}
}

// References returns the names of the tasks that the task runs: those of
// deps, and those of the steps, where a name with ${ITEM} stands for one
// name for each item of the step.
func (task Task) References() []string {
	names := slices.Clone(task.Deps)

	add := func(action Action) {
		if action.Task == "" {
			return
		}

		if len(action.For) == 0 {
			names = append(names, action.Task)
		}

		for _, item := range action.For {
			names = append(names, ExpandItem(action.Task, item))
		}
	}

	for _, step := range task.Commands {
		add(step.Action())

		for _, action := range step.Parallel {
			add(action)
		}
	}

	for _, action := range task.Finally {
		add(action)
	}

	return names
}

// ItemReference is what stands for the item of `for` in a step.
const ItemReference = "${ITEM}"

// ExpandItem replaces the item reference of text with item.
func ExpandItem(text, item string) string {
	return strings.ReplaceAll(text, ItemReference, item)
}

func (action Action) validate(parallel bool) error {
	kinds := 0

	if !action.Command.Empty() {
		kinds++
	}

	if action.Task != "" {
		kinds++
	}

	what := "a step"

	if parallel {
		what = "an entry of parallel"
	}

	if kinds != 1 {
		return fmt.Errorf("%s needs one of command and task", what)
	}

	if !action.Command.Empty() {
		if err := action.Command.validate(); err != nil {
			return fmt.Errorf("%s needs %w", what, err)
		}
	}

	if action.WorkingDirectory != "" && !localPath(ExpandItem(action.WorkingDirectory, "item")) {
		return fmt.Errorf(
			"%s needs a workingDirectory relative to the project root, not %q",
			what, action.WorkingDirectory,
		)
	}

	for _, item := range action.For {
		if strings.TrimSpace(item) == "" || strings.ContainsRune(item, 0) {
			return fmt.Errorf("%s has an empty item in for", what)
		}
	}

	if err := validateTaskEnv(action.Env); err != nil {
		return fmt.Errorf("%s has %w", what, err)
	}

	for _, platform := range action.Platforms {
		if !slices.Contains(TaskPlatforms, platform) {
			return fmt.Errorf(
				"%s has the unknown platform %q; use %s",
				what, platform, strings.Join(TaskPlatforms, ", "),
			)
		}
	}

	if action.Timeout != "" {
		if limit, err := time.ParseDuration(action.Timeout); err != nil || limit <= 0 {
			return fmt.Errorf(
				"%s has the timeout %q, which is not a time such as 90s or 10m",
				what, action.Timeout,
			)
		}
	}

	return nil
}

func validateTaskEnv(env map[string]string) error {
	for _, name := range slices.Sorted(maps.Keys(env)) {
		if !environmentVariableName.MatchString(name) {
			return fmt.Errorf("an invalid env name %q", name)
		}

		if strings.ContainsRune(env[name], 0) {
			return fmt.Errorf("a null byte in the value of env %s", name)
		}
	}

	return nil
}

// validateSteps checks the new fields of a task: commands, deps, env,
// requires, preconditions, finally and aliases.
func (task Task) validateSteps(name string) error {
	fail := func(format string, args ...any) error {
		return fmt.Errorf("task %q: "+format, append([]any{name}, args...)...)
	}

	for index, step := range task.Commands {
		number := index + 1

		if len(step.Parallel) > 0 {
			if !step.Command.Empty() || step.Task != "" || len(step.For) > 0 {
				return fail(
					"step %d sets parallel with command, task or for; set those on its entries",
					number,
				)
			}

			for _, action := range step.Parallel {
				if err := action.validate(true); err != nil {
					return fail("step %d: %w", number, err)
				}
			}

			continue
		}

		if step.FailFast {
			return fail("step %d sets failFast, which is for a step with parallel", number)
		}

		if err := step.Action().validate(false); err != nil {
			return fail("step %d: %w", number, err)
		}
	}

	for index, action := range task.Finally {
		if err := action.validate(false); err != nil {
			return fail("finally %d: %w", index+1, err)
		}
	}

	if err := validateTaskEnv(task.Env); err != nil {
		return fail("%w", err)
	}

	seen := map[string]bool{}

	for _, requirement := range task.Requires {
		if !environmentVariableName.MatchString(requirement.Name) {
			return fail("requires has an invalid name %q", requirement.Name)
		}

		if seen[requirement.Name] {
			return fail("requires lists %s more than once", requirement.Name)
		}

		seen[requirement.Name] = true
	}

	for index, precondition := range task.Preconditions {
		if err := precondition.Command.validate(); err != nil {
			return fail("precondition %d needs %w", index+1, err)
		}
	}

	for _, dep := range task.Deps {
		if dep == name {
			return fail("deps names the task itself")
		}
	}

	for _, alias := range task.Aliases {
		if !ValidName(alias) || alias == name {
			return fail("the alias %q is not another valid task name", alias)
		}
	}

	return nil
}

// validateTaskGraph checks what the tasks say about each other: that the
// tasks that they run exist, that no task runs itself through others, and
// that no two tasks share a name or an alias. known tells whether a task
// that is not in tasks exists, such as one of a plugin.
func validateTaskGraph(tasks map[string]Task, known func(string) bool) []error {
	var problems []error

	names := slices.Sorted(maps.Keys(tasks))
	owner := map[string]string{}

	for _, name := range names {
		for _, alias := range tasks[name].Aliases {
			_, task := tasks[alias]

			switch {
			case task:
				problems = append(problems, entry(
					fmt.Errorf("the alias %q is the name of another task", alias), "tasks", name,
				))
			case owner[alias] != "":
				problems = append(problems, entry(
					fmt.Errorf("the alias %q is also an alias of task %q", alias, owner[alias]),
					"tasks", name,
				))
			default:
				owner[alias] = name
			}
		}
	}

	resolve := func(name string) string {
		if primary := owner[name]; primary != "" {
			return primary
		}

		return name
	}

	for _, name := range names {
		for _, reference := range tasks[name].References() {
			if _, local := tasks[resolve(reference)]; !local && !known(reference) {
				problems = append(problems, entry(
					fmt.Errorf("runs the unknown task %q", reference), "tasks", name,
				))
			}
		}
	}

	// A depth-first walk: a task that is reached again while it is being
	// walked runs itself.
	const walking, done = 1, 2

	state := map[string]int{}

	var walk func(name string, path []string) bool

	walk = func(name string, path []string) bool {
		name = resolve(name)

		if _, local := tasks[name]; !local || state[name] == done {
			return false
		}

		path = append(path, name)

		if state[name] == walking {
			start := slices.Index(path, name)

			problems = append(problems, entry(
				fmt.Errorf("runs itself: %s", strings.Join(path[start:], " → ")), "tasks", name,
			))

			return true
		}

		state[name] = walking

		for _, reference := range tasks[name].References() {
			if walk(reference, path) {
				state[name] = done

				return true
			}
		}

		state[name] = done

		return false
	}

	for _, name := range names {
		walk(name, nil)
	}

	return problems
}
