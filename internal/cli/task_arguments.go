package cli

import (
	"errors"
	"fmt"
	"slices"

	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/shellargs"
)

// taskArguments are the arguments of a task as one of its commands gets
// them.
type taskArguments struct {
	values []string
	// referenced limits them to a command that references them, as "$@"
	// or $1: nothing is added to the end of another one. It is set for the
	// commands of a task that has several.
	referenced bool
}

// whenReferenced are the same arguments for a command that gets them only
// when it references them.
func (args taskArguments) whenReferenced() taskArguments {
	args.referenced = true

	return args
}

// argumentsError refuses the arguments given to a task that has no safe
// place for them.
type argumentsError struct {
	task, reason, advice string
}

func (err argumentsError) Error() string {
	return fmt.Sprintf(
		"task %q cannot take arguments: %s; %s, or run the task without arguments",
		err.task, err.reason, err.advice,
	)
}

// taskShell returns the words that run script in a shell for the task
// name. The arguments are the positional parameters of the shell, so that
// they are never read as shell text; the end of a script that does not
// reference them gets "$@" where that can only be arguments.
func taskShell(name, script string, args taskArguments) ([]string, error) {
	if len(args.values) == 0 {
		return []string{"sh", "-c", script}, nil
	}

	placement := shellargs.Read(script)

	switch {
	case placement.References:
	case args.referenced:
		return []string{"sh", "-c", script}, nil
	case placement.Appended == "":
		return nil, argumentsError{
			task: name, reason: "its command " + placement.Reason,
			advice: "write " + shellargs.Reference + " in the command where the arguments belong",
		}
	default:
		script = placement.Appended
	}

	return append([]string{"sh", "-c", script, name}, args.values...), nil
}

// taskSteps are the steps of the task. A task of a Compose service may
// have no command: then it runs the command of the service, or gives the
// service the arguments in its place.
func taskSteps(task project.Task) []project.Step {
	steps := task.Steps()

	if len(steps) == 0 && task.Compose != nil && len(task.Deps) == 0 {
		return []project.Step{{}}
	}

	return steps
}

// severalSteps tells whether the steps run more than one command, so that
// none of them is the one that arguments are added to.
func severalSteps(steps []project.Step) bool {
	return len(steps) > 1 || len(steps) == 1 && len(steps[0].Parallel) > 0
}

// referencesArguments tells whether a command of the steps or of finally
// says where the arguments go.
func referencesArguments(task project.Task) bool {
	references := func(action project.Action) bool {
		return shellargs.Read(action.Command.Shell).References ||
			shellargs.Read(action.If).References
	}

	return slices.ContainsFunc(task.Commands, func(step project.Step) bool {
		return references(step.Action()) || slices.ContainsFunc(step.Parallel, references)
	}) || slices.ContainsFunc(task.Finally, references)
}

// argumentPlace tells where the arguments given to the task name go, as a
// sentence for its help, or fails with an argumentsError when it has no
// place for them.
func argumentPlace(config project.Effective, name string, stack ...string) (string, error) {
	task, name, err := findTask(config, name)

	if err != nil {
		return "", err
	}

	steps := taskSteps(task.Task)

	switch {
	case len(steps) == 0:
		return "", argumentsError{
			task:   name,
			reason: "it only runs other tasks",
			advice: "give it a command that takes them",
		}
	case severalSteps(steps) && !referencesArguments(task.Task):
		return "", argumentsError{
			task:   name,
			reason: "it has several steps, and none of them says where the arguments go",
			advice: "write " + shellargs.Reference +
				" in the command of each step that gets them, as a string",
		}
	case severalSteps(steps):
		return "Each step that references them, as " + shellargs.Reference + " or $1, gets them.", nil
	}

	step := steps[0]

	switch {
	case step.Task != "":
		target := step.Task

		if len(step.For) > 0 {
			target = project.ExpandItem(target, step.For[0])
		}

		// A task that runs itself is reported when its steps are read.
		if slices.Contains(stack, name) {
			return "", nil
		}

		if _, err := argumentPlace(config, target, append(stack, name)...); err != nil {
			return "", err
		}

		return "They go to the task " + target + ".", nil
	case step.Command.Empty():
		return "They go to the Compose service " + task.Compose.Service +
			", in place of its command.", nil
	case step.Command.Shell == "":
		return "They are added to the end of the command.", nil
	}

	placement := shellargs.Read(step.Command.Shell)

	if placement.References {
		return "The command says where they go, with " + shellargs.Reference + " or $1.", nil
	}

	_, err = taskShell(name, step.Command.Shell, taskArguments{values: []string{""}})

	return "They are added to the end of the command.", err
}

// inStep adds the step to an error, unless it is one about the arguments
// of the task, which names the task and what to do.
func inStep(err error, name, part string, number int) error {
	var refused argumentsError

	if errors.As(err, &refused) {
		return err
	}

	return fmt.Errorf("task %q, %s %d: %w", name, part, number, err)
}
