package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/TaitoUnited/taito-go/internal/ops"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/ui"
)

// taskNode is a part of a compound task as it runs: a command, or nodes
// that run one after another or at the same time.
type taskNode struct {
	// label names the node in a plan and before its output in parallel.
	label string
	// plan is the command of a node that runs one.
	plan *taskPlan
	// children run in order, or at the same time when parallel is set, and
	// finally run after them, also when one of them failed.
	children []taskNode
	finally  []taskNode
	parallel bool
	failFast bool
	// kind tells what the node is, for the plan: a task, a dependency, a
	// precondition, a step.
	kind string
	// once is the task of a dependency, which runs once in an invocation.
	once string
	// condition is the shell command of if, which runs as its plan, and
	// skipped tells why the node does not run on this computer.
	condition *taskPlan
	skipped   string
	// message is printed when a precondition fails.
	message     string
	ignoreError bool
	timeout     time.Duration
}

// taskCompiler reads a compound task into nodes.
type taskCompiler struct {
	config project.Effective
	// base holds what the caller gives every command of the task: the
	// image tag, variables and secrets.
	base taskPlan
	// questions are the confirm questions of the tasks, each once.
	questions []string
	asked     map[string]bool
}

// compileTask reads the task of plan and the tasks that it runs into
// nodes, and returns the questions to ask before they run. It fails for
// what would fail the run later: a task that is missing or runs itself, a
// required value that is not set.
func compileTask(plan taskPlan) (taskNode, []string, error) {
	compiler := &taskCompiler{config: plan.config, base: plan, asked: map[string]bool{}}
	node, err := compiler.task(
		plan.name, taskArguments{values: plan.arguments}, nil, plan.given, nil,
	)

	return node, compiler.questions, err
}

// leaf is the node of one command of the task name.
func (compiler *taskCompiler) leaf(
	name string,
	task project.ResolvedTask,
	command project.Command,
	directory string,
	env []string,
	args taskArguments,
) (taskNode, error) {
	plan, err := commandPlan(compiler.config, name, task, command, args)

	if err != nil {
		return taskNode{}, err
	}

	if directory != "" {
		plan.directory = filepath.Join(compiler.config.Directory, filepath.FromSlash(directory))
	}

	plan.imageTag = compiler.base.imageTag
	plan.variables = compiler.base.variables
	plan.env = env
	plan.secrets = compiler.base.secrets
	plan.secretNames = compiler.base.secretNames
	plan.proxy = compiler.base.proxy

	label := name

	if !command.Empty() {
		label = filepath.Base(strings.Fields(command.String())[0])
	}

	return taskNode{label: label, plan: &plan, kind: "step"}, nil
}

// task is the node of the task name, which gets args. inherited are the
// env entries of the task that runs it, which its own env replaces, and
// given those that were given to it: by the step that runs it, and as
// NAME=value arguments. stack holds the tasks that are being read.
func (compiler *taskCompiler) task(
	name string,
	args taskArguments,
	inherited, given, stack []string,
) (taskNode, error) {
	task, name, err := findTask(compiler.config, name)

	if err != nil {
		return taskNode{}, err
	}

	if slices.Contains(stack, name) {
		return taskNode{}, fmt.Errorf(
			"task %q runs itself: %s", name, strings.Join(append(stack, name), " → "),
		)
	}

	if len(args.values) > 0 {
		if _, err := argumentPlace(compiler.config, name); err != nil {
			return taskNode{}, err
		}
	}

	stack = append(slices.Clone(stack), name)
	env := slices.Concat(inherited, envEntries(task.Env), given)

	if err := required(name, task.Task, env); err != nil {
		return taskNode{}, err
	}

	if task.Confirm != "" && !compiler.asked[name] {
		compiler.asked[name] = true
		compiler.questions = append(compiler.questions, task.Confirm)
	}

	node := taskNode{label: name, kind: "task"}

	for _, precondition := range task.Preconditions {
		check, err := compiler.leaf(
			name, task, precondition.Command, "", env, args.whenReferenced(),
		)

		if err != nil {
			return taskNode{}, err
		}

		check.kind = "precondition"
		check.message = precondition.Message

		node.children = append(node.children, check)
	}

	for _, dependency := range task.Deps {
		// A dependency does not depend on what runs it, as it runs once:
		// it gets the values that were given to the command.
		child, err := compiler.task(
			dependency, taskArguments{}, nil, compiler.base.given, stack,
		)

		if err != nil {
			return taskNode{}, err
		}

		child.kind, child.once = "dependency", child.label

		node.children = append(node.children, child)
	}

	steps, own := taskSteps(task.Task), args

	// No step of several is the one that the arguments are added to.
	if severalSteps(steps) {
		own = args.whenReferenced()
	}

	for index, step := range steps {
		child, err := compiler.step(name, task, step, env, own, stack)

		if err != nil {
			return taskNode{}, inStep(err, name, "step", index+1)
		}

		node.children = append(node.children, child...)
	}

	for index, action := range task.Finally {
		children, err := compiler.action(name, task, action, env, args.whenReferenced(), stack)

		if err != nil {
			return taskNode{}, inStep(err, name, "finally", index+1)
		}

		node.finally = append(node.finally, children...)
	}

	return node, nil
}

// step is the nodes of a step of the task name.
func (compiler *taskCompiler) step(
	name string,
	task project.ResolvedTask,
	step project.Step,
	env []string,
	args taskArguments,
	stack []string,
) ([]taskNode, error) {
	if len(step.Parallel) == 0 {
		return compiler.action(name, task, step.Action(), env, args, stack)
	}

	group := taskNode{label: "parallel", kind: "parallel", parallel: true, failFast: step.FailFast}

	for _, action := range step.Parallel {
		children, err := compiler.action(name, task, action, env, args, stack)

		if err != nil {
			return nil, err
		}

		group.children = append(group.children, children...)
	}

	uniqueLabels(group.children)

	return []taskNode{group}, nil
}

// uniqueLabels numbers the labels that repeat, so that the output of each
// node of parallel can be told apart.
func uniqueLabels(nodes []taskNode) {
	count, seen := map[string]int{}, map[string]int{}

	for _, node := range nodes {
		count[node.label]++
	}

	for index, node := range nodes {
		if count[node.label] > 1 {
			seen[node.label]++
			nodes[index].label = fmt.Sprintf("%s-%d", node.label, seen[node.label])
		}
	}
}

// action is the nodes of what a step runs: one, or one for each item of
// for.
func (compiler *taskCompiler) action(
	name string,
	task project.ResolvedTask,
	action project.Action,
	env []string,
	args taskArguments,
	stack []string,
) ([]taskNode, error) {
	items := action.For

	if len(items) == 0 {
		items = []string{""}
	}

	var limit time.Duration

	if action.Timeout != "" {
		limit, _ = time.ParseDuration(action.Timeout)
	}

	nodes := make([]taskNode, 0, len(items))

	for _, item := range items {
		expand := func(text string) string {
			if len(action.For) == 0 {
				return text
			}

			return project.ExpandItem(text, item)
		}

		var given []string

		for _, entry := range envEntries(action.Env) {
			given = append(given, expand(entry))
		}

		if len(action.For) > 0 {
			given = append(given, "ITEM="+item)
		}

		own := slices.Concat(env, given)

		directory := expand(action.WorkingDirectory)

		var (
			node taskNode
			err  error
		)

		if action.Task != "" {
			passed := args

			if args.referenced {
				passed = taskArguments{}
			}

			node, err = compiler.task(expand(action.Task), passed, env, given, stack)
		} else {
			command := action.Command

			if len(command.Args) > 0 {
				command = project.ListCommand(command.Args...)

				for index, word := range command.Args {
					command.Args[index] = expand(word)
				}
			}

			node, err = compiler.leaf(name, task, command, directory, own, args)
		}

		if err != nil {
			return nil, err
		}

		if len(action.For) > 0 {
			node.label = item
		}

		if action.If != "" {
			condition, err := compiler.leaf(
				name, task, project.ShellCommand(action.If), directory, own, args.whenReferenced(),
			)

			if err != nil {
				return nil, err
			}

			node.condition = condition.plan
		}

		if len(action.Platforms) > 0 && !slices.Contains(action.Platforms, runtime.GOOS) {
			node.skipped = "it is for " + strings.Join(
				action.Platforms,
				", ",
			) + ", not " + runtime.GOOS
		}

		node.ignoreError = action.IgnoreError
		node.timeout = limit

		nodes = append(nodes, node)
	}

	return nodes, nil
}

// taskRunner runs the nodes of a compound task.
type taskRunner struct {
	app *App
	// done holds the dependencies that ran, or are running, by task.
	mu   sync.Mutex
	done map[string]*dependencyRun
}

type dependencyRun struct {
	once sync.Once
	err  error
}

// runCompound runs the compound task of plan: it asks the questions of
// the tasks, and runs their nodes.
func (app *App) runCompound(ctx context.Context, plan taskPlan) error {
	node, questions, err := compileTask(plan)

	if err != nil {
		return err
	}

	for _, question := range questions {
		if plan.confirm == nil {
			break
		}

		if err := plan.confirm(question); err != nil {
			return err
		}
	}

	runner := &taskRunner{app: app, done: map[string]*dependencyRun{}}

	return runner.run(ctx, node, app.streams(), process.Interactive(app.Stdout))
}

// run runs a node with the streams, and tty tells whether a command may
// have a terminal.
func (runner *taskRunner) run(
	ctx context.Context,
	node taskNode,
	streams process.IO,
	tty bool,
) error {
	if node.once != "" {
		runner.mu.Lock()

		ran, found := runner.done[node.once]

		if !found {
			ran = &dependencyRun{}
			runner.done[node.once] = ran
		}

		runner.mu.Unlock()

		once := node
		once.once = ""

		ran.once.Do(func() { ran.err = runner.run(ctx, once, streams, tty) })

		return ran.err
	}

	if node.skipped != "" {
		runner.note(streams, ui.Muted, "skipping %s: %s", node.label, node.skipped)

		return nil
	}

	if node.condition != nil {
		quiet := process.IO{Stdout: io.Discard, Stderr: streams.Stderr}

		if err := runner.command(ctx, *node.condition, quiet, false); err != nil {
			if ctx.Err() != nil {
				return err
			}

			if runner.app.verbose {
				runner.note(streams, ui.Muted, "skipping %s: its condition failed", node.label)
			}

			return nil
		}
	}

	if node.timeout > 0 {
		limited, cancel := context.WithTimeout(ctx, node.timeout)

		defer cancel()

		err := runner.body(limited, node, streams, tty)

		if err != nil && errors.Is(limited.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
			return fmt.Errorf("%s did not end in %s", node.label, node.timeout)
		}

		return err
	}

	return runner.body(ctx, node, streams, tty)
}

func (runner *taskRunner) note(streams process.IO, tone ui.Tone, format string, args ...any) {
	if streams.Stderr != nil {
		writeNote(streams.Stderr, tone, format, args...)
	}
}

// body runs what the node holds: its command, or its children and then
// its finally.
func (runner *taskRunner) body(
	ctx context.Context,
	node taskNode,
	streams process.IO,
	tty bool,
) error {
	if node.plan != nil {
		err := runner.command(ctx, *node.plan, streams, tty)

		if err != nil && node.kind == "precondition" {
			message := node.message

			if message == "" {
				message = "the check '" + strings.Join(node.plan.shown(), " ") + "' failed"
			}

			return fmt.Errorf("task %q does not run: %s", node.plan.name, message)
		}

		return err
	}

	if node.parallel {
		return runner.parallel(ctx, node, streams)
	}

	// A task with several steps says which of them starts.
	announce := func(int, taskNode) {}

	if total := len(node.children) + len(node.finally); total > 1 && streams.Stderr != nil {
		announce = func(number int, child taskNode) {
			_ = ui.Write(streams.Stderr, ui.StepLine{
				Name: node.label, Number: number, Total: total,
				Text: child.stepText(number > len(node.children)),
			})
		}
	}

	err := runner.sequence(ctx, node.children, streams, tty, 1, announce)

	// What finally runs must run also after an interrupt, which cancelled
	// the context.
	if len(node.finally) > 0 {
		last := runner.sequence(
			context.WithoutCancel(ctx), node.finally, streams, tty, len(node.children)+1, announce,
		)

		if err == nil {
			err = last
		}
	}

	return err
}

// stepText says what the node is as a step: a check, a dependency, the
// entries that run at the same time, or what always runs last.
func (node taskNode) stepText(finally bool) string {
	switch {
	case finally:
		return "finally"
	case node.parallel:
		labels := make([]string, len(node.children))

		for index, child := range node.children {
			labels[index] = child.label
		}

		return "parallel: " + strings.Join(labels, ", ")
	case node.plan != nil:
		// The start of the command says more than its first word.
		command := []rune(strings.Join(strings.Fields(strings.Join(node.plan.shown(), " ")), " "))

		if len(command) > stepTextWidth {
			command = append(command[:stepTextWidth-1], '…')
		}

		return string(command)
	}

	return node.kind + " " + node.label
}

// stepTextWidth is how much of a command the line of a step shows.
const stepTextWidth = 60

func (runner *taskRunner) sequence(
	ctx context.Context,
	nodes []taskNode,
	streams process.IO,
	tty bool,
	first int,
	announce func(number int, child taskNode),
) error {
	for index, child := range nodes {
		announce(first+index, child)

		err := runner.run(ctx, child, streams, tty)

		switch {
		case err == nil:
		case child.ignoreError && ctx.Err() == nil:
			runner.note(streams, ui.Warn, "%s failed and the task goes on: %v", child.label, err)
		default:
			return err
		}
	}

	return nil
}

// parallel runs the children of the node at the same time, each with its
// label before every line that it writes, and returns the first failure
// in the order of the children.
func (runner *taskRunner) parallel(ctx context.Context, node taskNode, streams process.IO) error {
	ctx, cancel := context.WithCancel(ctx)

	defer cancel()

	width := 0

	for _, child := range node.children {
		width = max(width, len(child.label))
	}

	// In a terminal each entry has a colour of its own before its lines.
	stdout, stderr := streams.Stdout, streams.Stderr
	styled := [2]bool{ui.Terminal(stdout), ui.Terminal(stderr)}

	if styled[0] {
		stdout = ui.Writer(stdout)
	}

	if styled[1] {
		stderr = ui.Writer(stderr)
	}

	prefix := func(index int, terminal bool) string {
		label := node.children[index].label

		if terminal {
			return ui.LinePrefix(index, label, width)
		}

		return label + strings.Repeat(" ", width-len(label)) + " | "
	}

	var (
		lock    sync.Mutex
		group   sync.WaitGroup
		results = make([]error, len(node.children))
		took    = make([]time.Duration, len(node.children))
		// ignored tells which entries failed with ignoreError, and stopper
		// is the entry whose failure stopped the others with failFast.
		ignored = make([]bool, len(node.children))
		stopper = -1
	)

	for index, child := range node.children {
		stdout := &prefixWriter{lock: &lock, out: stdout, prefix: prefix(index, styled[0])}
		stderr := &prefixWriter{lock: &lock, out: stderr, prefix: prefix(index, styled[1])}
		own := process.IO{Stdout: stdout, Stderr: stderr}

		group.Go(func() {
			started := time.Now()
			err := runner.run(ctx, child, own, false)
			took[index] = time.Since(started)

			stdout.flush()
			stderr.flush()

			// An interrupt stops the task, as it does between the steps
			// of a sequence.
			if err != nil && child.ignoreError && ctx.Err() == nil {
				runner.note(own, ui.Warn, "failed and the task goes on: %v", err)
				stderr.flush()

				ignored[index], err = true, nil
			}

			results[index] = err

			if err != nil && node.failFast {
				lock.Lock()

				if stopper < 0 {
					stopper = index
				}

				lock.Unlock()
				cancel()
			}
		})
	}

	group.Wait()

	var failed []string

	outcomes := make(ui.Outcomes, len(node.children))

	for index, err := range results {
		outcome := ui.Outcome{
			Name: node.children[index].label, Tone: ui.Good,
			Detail: took[index].Round(100 * time.Millisecond).String(),
		}

		switch {
		case err != nil && stopper >= 0 && stopper != index:
			outcome.Tone, outcome.Detail = ui.Warn, "stopped"
		case err != nil:
			outcome.Tone = ui.Bad
		case ignored[index]:
			outcome.Tone, outcome.Detail = ui.Warn, "failed, ignored"
		}

		if err != nil {
			failed = append(failed, node.children[index].label)
		}

		outcomes[index] = outcome
	}

	// In a terminal the list tells how each entry ended; elsewhere a note
	// names those that failed.
	if streams.Stderr != nil && ui.Terminal(streams.Stderr) {
		_ = ui.Write(streams.Stderr, outcomes)
	} else if len(failed) > 0 {
		runner.note(streams, ui.Bad, "failed in parallel: %s", strings.Join(failed, ", "))
	}

	if len(failed) == 0 {
		return nil
	}

	// With failFast the others failed because they were stopped.
	if stopper >= 0 {
		return results[stopper]
	}

	return results[slices.IndexFunc(results, func(err error) bool { return err != nil })]
}

// command runs one command of a task.
func (runner *taskRunner) command(
	ctx context.Context,
	plan taskPlan,
	streams process.IO,
	tty bool,
) error {
	command, cleanup, err := runner.app.prepareTask(ctx, plan, tty)

	defer cleanup()

	if err != nil {
		return err
	}

	return process.StatusOf(process.Use(runner.app.Runner).Run(ctx, command, streams))
}

// shown is the command of the plan as the task wrote it, without the
// shell that runs a string.
func (plan taskPlan) shown() []string {
	if len(plan.command) >= 3 && plan.command[0] == "sh" && plan.command[1] == "-c" {
		return plan.command[2:3]
	}

	return plan.command
}

// prefixWriter writes each line with a prefix, whole lines at a time, so
// that the lines of commands that run at the same time do not mix.
type prefixWriter struct {
	lock    *sync.Mutex
	out     io.Writer
	prefix  string
	pending []byte
}

func (writer *prefixWriter) Write(data []byte) (int, error) {
	writer.lock.Lock()
	defer writer.lock.Unlock()

	writer.pending = append(writer.pending, data...)

	for {
		end := slices.Index(writer.pending, '\n')

		if end < 0 {
			return len(data), nil
		}

		if err := writer.line(writer.pending[:end+1]); err != nil {
			return len(data), err
		}

		writer.pending = writer.pending[end+1:]
	}
}

func (writer *prefixWriter) line(line []byte) error {
	if writer.out == nil {
		return nil
	}

	// A progress line that returns to its start shows as its last state.
	if index := strings.LastIndexByte(strings.TrimRight(string(line), "\r\n"), '\r'); index >= 0 {
		line = line[index+1:]
	}

	_, err := io.WriteString(writer.out, writer.prefix+string(line))

	return err
}

// flush writes a last line that did not end in a line break.
func (writer *prefixWriter) flush() {
	writer.lock.Lock()
	defer writer.lock.Unlock()

	if len(writer.pending) > 0 {
		_ = writer.line(append(writer.pending, '\n'))
		writer.pending = nil
	}
}

// taskStepReport is a command of a compound task in a plan.
type taskStepReport struct {
	// Task is the task of the command, which is another task than that of
	// the plan for a dependency and a task that a step runs.
	Task      string   `json:"task"`
	Directory string   `json:"directory"`
	Arguments []string `json:"arguments"`
	// Notes tell when the command runs: as a dependency, at the same time
	// as others, under a condition.
	Notes []string `json:"notes,omitempty"`
}

// plannedStep is a command of a compound task with what its plan says.
type plannedStep struct {
	plan  taskPlan
	notes []string
}

// planned lists the commands of the node in the order of the plan. A
// dependency is listed once.
func (node taskNode) planned(notes []string, seen map[string]bool, steps *[]plannedStep) {
	if node.once != "" {
		if seen[node.once] {
			return
		}

		seen[node.once] = true
		notes = append(slices.Clone(notes), "dependency "+node.once+", which runs once")
	}

	if node.kind == "precondition" {
		notes = append(slices.Clone(notes), "a check: the task does not start when it fails")
	}

	if node.skipped != "" {
		notes = append(slices.Clone(notes), "skipped: "+node.skipped)
	}

	if node.condition != nil {
		notes = append(
			slices.Clone(notes),
			"only if this succeeds: "+strings.Join(node.condition.shown(), " "),
		)
	}

	if node.ignoreError {
		notes = append(slices.Clone(notes), "the task goes on when this fails")
	}

	if node.timeout > 0 {
		notes = append(slices.Clone(notes), "stopped after "+node.timeout.String())
	}

	if node.plan != nil {
		*steps = append(*steps, plannedStep{plan: *node.plan, notes: notes})

		return
	}

	for _, child := range node.children {
		own := notes

		if node.parallel {
			others := make([]string, 0, len(node.children))

			for _, other := range node.children {
				others = append(others, other.label)
			}

			own = append(
				slices.Clone(notes),
				"at the same time: "+strings.Join(
					others,
					", ",
				)+"; output prefixed with "+child.label,
			)
		}

		child.planned(own, seen, steps)
	}

	for _, child := range node.finally {
		child.planned(
			append(slices.Clone(notes), "finally: runs also when a step failed"), seen, steps,
		)
	}
}

// writeCompoundPlan prints the commands of a compound task in the order
// in which they run, without running one.
func (app *App) writeCompoundPlan(plan taskPlan) error {
	node, questions, err := compileTask(plan)

	if err != nil {
		return err
	}

	var steps []plannedStep

	node.planned(nil, map[string]bool{}, &steps)

	report := taskReport{
		SchemaVersion: 1,
		ConfigPath:    plan.config.Path,
		Environment:   plan.config.Environment,
		Name:          plan.name,
		Directory:     plan.directory,
		Image:         plan.image,
		Arguments:     []string{},
		Variables:     plan.variableNames(),
		Proxy:         plan.proxy,
		Confirm:       questions,
	}

	commands := make([]process.Command, len(steps))

	for index, step := range steps {
		invocation, err := step.plan.invocation(false)

		if err != nil {
			return err
		}

		// The plan reads no secret, but fails like the task would.
		for _, secret := range slices.Concat(
			sortedValues(step.plan.secretRefs), sortedValues(step.plan.secretFiles),
		) {
			if err := ops.CheckSecret(plan.config, secret); err != nil {
				return fmt.Errorf(
					"resolve the secret %s for task %q: %w",
					secret,
					step.plan.name,
					err,
				)
			}
		}

		commands[index] = step.plan.process(invocation)
		report.Steps = append(report.Steps, taskStepReport{
			Task:      step.plan.name,
			Directory: step.plan.directory,
			Arguments: invocation,
			Notes:     step.notes,
		})
	}

	return app.write(report, func(out io.Writer) error {
		text := newPlanHeader(out)
		text.line("# Configuration", report.ConfigPath)
		text.line("# Environment", report.Environment)
		text.line("# Task", report.Name)

		if len(report.Variables) > 0 {
			text.line("# Variables", strings.Join(report.Variables, ", "))
		}

		if report.Proxy != "" {
			text.line("# Proxy", report.Proxy)
		}

		for _, question := range questions {
			text.line("# Asks first", question)
		}

		if err := text.flush(); err != nil {
			return err
		}

		blocks := make([]ui.Block, 0, len(commands)+1)

		if text.terminal {
			blocks = append(blocks, ui.Text(""))
		}

		for index, command := range commands {
			block := planStep(command)
			block.Number = index + 1
			block.Notes = steps[index].notes

			// Without a terminal a step is its command alone, so what
			// decides whether and when it runs is a comment before it.
			if !text.terminal {
				for _, note := range steps[index].notes {
					blocks = append(blocks, ui.Text("# "+note))
				}
			}

			blocks = append(blocks, block)
		}

		return ui.Write(out, blocks...)
	})
}

// sortedValues are the values of a map in the order of its keys.
func sortedValues(values map[string]string) []string {
	sorted := make([]string, 0, len(values))

	for _, key := range sortedKeys(values) {
		sorted = append(sorted, values[key])
	}

	return sorted
}
