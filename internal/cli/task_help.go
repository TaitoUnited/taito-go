package cli

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/shortform"
	"github.com/TaitoUnited/taito-go/internal/ui"
)

// helpAlone tells whether -h or --help is all that args hold.
func helpAlone(args []string) bool {
	return len(args) == 1 && (args[0] == "-h" || args[0] == "--help")
}

// asksTaskHelp tells whether cmd with args asks for the help of a task:
// -h or --help is the only argument after the name of the task, or after
// its address. After a -- the task gets it.
func (app *App) asksTaskHelp(cmd *cobra.Command, args []string) bool {
	return commandWords(cmd) == "task run" && len(args) > 1 && cmd.ArgsLenAtDash() != 0 &&
		(helpAlone(args[1:]) || app.taskHelp)
}

// asksMigrateHelp tells whether cmd with args asks for the help of a
// command of database migrate: -h or --help is the only argument after the
// target. Without this the task or the tool of the migration would run
// with it. After a -- before the target the migration gets it. The target
// may be there twice, as in 'db deploy TARGET -h', where the alias adds the
// one that it finds in taito.yaml.
func asksMigrateHelp(cmd *cobra.Command, args []string) bool {
	if !strings.HasPrefix(commandWords(cmd), "database migrate ") || len(args) < 2 ||
		cmd.ArgsLenAtDash() == 0 {
		return false
	}

	return helpAlone(args[1:]) || args[1] == args[0] && helpAlone(args[2:])
}

// asksHelp tells whether cmd with args only prints help.
func (app *App) asksHelp(cmd *cobra.Command, args []string) bool {
	return app.asksTaskHelp(cmd, args) || asksMigrateHelp(cmd, args)
}

// writeTaskHelp prints the help of the task name, and runs nothing.
func (app *App) writeTaskHelp(root *cobra.Command, name string) error {
	config, err := app.resolve()

	if err != nil {
		return err
	}

	file, err := app.load()

	if err != nil {
		return configuration(err)
	}

	task, name, err := findTask(config, name)

	if err != nil {
		return err
	}

	if task.Internal {
		return internalTask(name)
	}

	place, refused := argumentPlace(config, name)

	var noPlace argumentsError

	if refused != nil && !errors.As(refused, &noPlace) {
		return refused
	}

	takes := refused == nil
	ways := taskWays(root, file, config, name, takes)

	var help strings.Builder

	section := func(heading string, lines ...string) {
		if len(lines) > 0 {
			help.WriteString("\n" + heading + "\n  " + strings.Join(lines, "\n  ") + "\n")
		}
	}

	usage := ways[0][0]

	if takes {
		usage += " [ARG ...]"
	}

	help.WriteString("Usage: " + usage + "\n")

	if task.Description != "" {
		help.WriteString("\n" + strings.TrimSpace(task.Description) + "\n")
	}

	section("Runs", taskSummary(task.Task)...)
	section("Requires", requirementNames(task.Task)...)

	if takes {
		section("Arguments", place)
	} else {
		section("Arguments", "None: "+noPlace.reason+".", "To take them, "+noPlace.advice+".")
	}

	width := 0

	for _, way := range ways {
		width = max(width, len(way[0]))
	}

	lines := make([]string, len(ways))

	for index, way := range ways {
		lines[index] = fmt.Sprintf("%-*s  %s", width, way[0], way[1])
	}

	section("Ways to run it", lines...)

	return ui.Write(app.Stdout, ui.Help(help.String()))
}

// taskWays are the command lines that run the task name, each with what
// it does, the shortest first. takes tells whether the task takes
// arguments.
func taskWays(
	root *cobra.Command,
	file project.File,
	config project.Effective,
	name string,
	takes bool,
) [][2]string {
	environments := slices.DeleteFunc(
		slices.Concat(file.Environments(), file.Patterns()),
		func(env string) bool { return env == project.LocalEnvironment },
	)
	in := "in an environment: " + strings.Join(environments, ", ")
	full := rootName + " task run "

	var ways [][2]string

	add := func(line, text string) { ways = append(ways, [2]string{line, text}) }

	if form, found := shortform.Find(name); (!found || form.NeedsTarget) &&
		!isNative(root, []string{name}) && !strings.Contains(name, ":") {
		add(rootName+" "+name, "in local")

		if len(environments) > 0 {
			add(rootName+" "+name+":ENV", in)
		}

		// The task NAME-TARGET is also the target TARGET of NAME.
		for index := range len(name) {
			group, target := name[:index], name[index+1:]

			if name[index] != '-' || group == "" || target == "" || file.Defines(target) ||
				shadowed(root, group) {
				continue
			}

			add(rootName+" "+group+":"+target+"[:ENV]", "the same task, as a target")
		}

		if takes {
			add(rootName+" "+name+":TARGET[:ENV]", targetText(config, name))
		}
	}

	add(full+name, "in local")

	if len(environments) > 0 {
		add(full+"--env ENV "+name, in)
	}

	add(full+"--plan "+name, "shows what would run")

	if takes {
		add(full+"-- "+name+" -h", "gives -h to the task itself")
	}

	return ways
}

// shadowed tells whether name is a command or an alias, which wins over
// a task.
func shadowed(root *cobra.Command, name string) bool {
	_, found := shortform.Find(name)

	return found || isNative(root, []string{name})
}

// targetText says what TARGET in the address of the task name is: the
// first argument, unless there is a task for the target.
func targetText(config project.Effective, name string) string {
	text := "with TARGET as the first argument"

	if len(taskSuffixes(name)(config)) > 0 {
		text += ", or the task " + name + "-TARGET"
	}

	return text
}

// taskSummary lists what the task runs, as taito.yaml has it: no secret
// is read, and no value that the task requires has to be set.
func taskSummary(task project.Task) []string {
	var lines []string

	add := func(prefix, text string) {
		for index, line := range strings.Split(strings.TrimSpace(text), "\n") {
			if index > 0 {
				prefix = strings.Repeat(" ", len(prefix))
			}

			lines = append(lines, strings.TrimRight(prefix+line, " "))
		}
	}

	for _, precondition := range task.Preconditions {
		add("check: ", commandText(precondition.Command))
	}

	for _, dependency := range task.Deps {
		add("first: ", "the task "+dependency)
	}

	steps := task.Steps()

	for index, step := range steps {
		number := ""

		if len(steps) > 1 {
			number = fmt.Sprintf("%d. ", index+1)
		}

		if len(step.Parallel) == 0 {
			add(number, actionText(step.Action()))

			continue
		}

		add(number, "at the same time:")

		for _, action := range step.Parallel {
			add(strings.Repeat(" ", len(number))+"- ", actionText(action))
		}
	}

	for _, action := range task.Finally {
		add("finally: ", actionText(action))
	}

	switch {
	case task.Compose != nil && len(steps) == 0 && len(task.Deps) == 0:
		add("", "the command of the Compose service "+task.Compose.Service)
	case task.Compose != nil:
		add("", "in the Compose service "+task.Compose.Service)
	case task.Image != "":
		add("", "in a container of "+task.Image)
	}

	if task.WorkingDirectory != "" {
		add("", "in the directory "+task.WorkingDirectory)
	}

	if task.Confirm != "" {
		add("", "after the question: "+task.Confirm)
	}

	return lines
}

// commandText is the command as taito.yaml has it.
func commandText(command project.Command) string {
	if command.Shell != "" {
		return command.Shell
	}

	return process.QuoteArgs(command.Args)
}

// actionText is what a step runs, with when it does.
func actionText(action project.Action) string {
	text := commandText(action.Command)

	if action.Task != "" {
		text = "the task " + action.Task
	}

	text = strings.TrimSpace(text)

	var notes []string

	if len(action.For) > 0 {
		notes = append(notes, "for each of "+strings.Join(action.For, ", "))
	}

	if action.If != "" {
		notes = append(notes, "if "+strings.TrimSpace(action.If))
	}

	if len(action.Platforms) > 0 {
		notes = append(notes, "on "+strings.Join(action.Platforms, ", "))
	}

	if len(notes) > 0 {
		text += "  (" + strings.Join(notes, "; ") + ")"
	}

	return text
}
