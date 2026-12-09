// Package workflow runs commands as ordered lists of named steps.
//
// Plugins contribute steps to the workflow of a command. A workflow can mix
// Go steps with external handlers, such as the executables of legacy Bash
// extensions, and it can be listed without running it (plan mode).
//
// Steps are ordered by phase, then by order number, then by a sort key. The
// order numbers are those of the former NN-suffixed handler files, so that
// external handlers keep their place among the built-in steps.
//
// An external handler takes over the rest of the workflow: it continues it
// itself, usually through a child process that resolves the remaining steps
// by reference (see Ref and Registry.Lookup). A Go step can do the same with
// Call.Continue, to clean up after the remaining steps or to change their
// arguments.
package workflow

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/ui"
)

// Phase groups the steps of a workflow.
type Phase uint8

const (
	// Main steps implement the command.
	Main Phase = iota
	// Before steps run before the command of every workflow, like the
	// former pre hooks.
	Before
	// After steps run after the command of every workflow, like the former
	// post hooks.
	After
)

// Rank is the position of the phase in a workflow: 0, 1 or 2.
func (phase Phase) Rank() int {
	switch phase {
	case Before:
		return 0
	case After:
		return 2
	default:
		return 1
	}
}

func (phase Phase) String() string {
	switch phase {
	case Before:
		return "before"
	case After:
		return "after"
	default:
		return "main"
	}
}

// RefPrefix starts the references of Go steps. The references keep a
// /PLUGIN/ part, as the paths of handler files had.
const RefPrefix = "go:/"

// Step is a named step that a plugin adds to a workflow.
type Step[R any] struct {
	Plugin string
	Name   string
	Phase  Phase
	// Order places the step among the steps of other plugins. It is the
	// number of the handler file that the step replaces.
	Order       int
	Description string
	// When reports whether the step applies; nil means always. It is
	// checked when the workflow is planned, so that plans leave out steps
	// that do not apply, and again before the step runs, because earlier
	// steps can change the state it depends on. Steps that run around the
	// command (middleware) use it instead of checking the command inside.
	When func(R) bool
	// Plan, when set, describes what the step would do in the current
	// state, for plans. Description is used otherwise.
	Plan func(R) string
	Run  func(R) error
}

// Applies reports whether the step applies to r.
func (step Step[R]) Applies(r R) bool {
	return step.When == nil || step.When(r)
}

// Describe returns the description of the step for r.
func (step Step[R]) Describe(r R) string {
	if step.Plan != nil {
		return step.Plan(r)
	}

	return step.Description
}

// Ref identifies the step in a planned workflow.
func (step Step[R]) Ref() string {
	return RefPrefix + step.Plugin + "/" + step.Name
}

// Registry holds the Go steps of the workflows of each command.
type Registry[R any] struct {
	commands map[string][]Step[R]
	hooks    []Step[R]
}

// Add adds steps to the workflow of command. Before and After steps run
// around every command, so they ignore command.
func (registry *Registry[R]) Add(command string, steps ...Step[R]) {
	if registry.commands == nil {
		registry.commands = map[string][]Step[R]{}
	}

	for _, step := range steps {
		if step.Plugin == "" || step.Name == "" || strings.ContainsAny(step.Plugin+step.Name, " \t\n/") {
			panic(fmt.Sprintf("workflow: invalid step %q of plugin %q", step.Name, step.Plugin))
		}

		if _, found := registry.Lookup(command, step.Ref()); found {
			panic(fmt.Sprintf("workflow: duplicate step %s of %q", step.Ref(), command))
		}

		if step.Phase == Main {
			registry.commands[command] = append(registry.commands[command], step)
		} else {
			registry.hooks = append(registry.hooks, step)
		}
	}
}

// Steps returns the steps of plugin for command, hooks included.
func (registry *Registry[R]) Steps(command, plugin string) []Step[R] {
	var steps []Step[R]

	for _, step := range slices.Concat(registry.hooks, registry.commands[command]) {
		if step.Plugin == plugin {
			steps = append(steps, step)
		}
	}

	return steps
}

// Has reports whether plugin has Go steps.
func (registry *Registry[R]) Has(plugin string) bool {
	found := false

	registry.Each(func(_ string, step Step[R]) { found = found || step.Plugin == plugin })

	return found
}

// Lookup finds a step of command by reference. Before and After steps are
// found for every command.
func (registry *Registry[R]) Lookup(command, ref string) (Step[R], bool) {
	for _, step := range slices.Concat(registry.commands[command], registry.hooks) {
		if step.Ref() == ref {
			return step, true
		}
	}

	return Step[R]{}, false
}

// Commands lists the commands that have Go steps, sorted.
func (registry *Registry[R]) Commands() []string {
	return slices.Sorted(maps.Keys(registry.commands))
}

// Each calls visit with every step: the hooks with an empty command, then
// the steps of each command in the order of Commands.
func (registry *Registry[R]) Each(visit func(command string, step Step[R])) {
	for _, step := range registry.hooks {
		visit("", step)
	}

	for _, command := range registry.Commands() {
		for _, step := range registry.commands[command] {
			visit(command, step)
		}
	}
}

// Entry is a step of a planned workflow: a Go step or an external handler.
type Entry[R any] struct {
	// Step is the Go step, or nil for an external handler.
	Step *Step[R]
	// Path is the executable of an external handler, or the reference of
	// a Go step that is not in a registry, such as an extension step.
	Path   string
	Plugin string
	Phase  Phase
	Order  int
	// Key orders entries of the same phase and order number.
	Key string
	// Label describes an external handler in plans.
	Label string
}

// Ref identifies the entry: the reference of a Go step or the path of an
// external handler.
func (entry Entry[R]) Ref() string {
	if entry.Path == "" && entry.Step != nil {
		return entry.Step.Ref()
	}

	return entry.Path
}

// Go plans a Go step.
func Go[R any](step Step[R], key string) Entry[R] {
	return Entry[R]{Step: &step, Plugin: step.Plugin, Phase: step.Phase, Order: step.Order, Key: key}
}

// External plans an external handler.
func External[R any](path, plugin string, phase Phase, order int) Entry[R] {
	return Entry[R]{Path: path, Plugin: plugin, Phase: phase, Order: order, Key: path}
}

// Sort orders entries by phase, order number and key.
func Sort[R any](entries []Entry[R]) {
	slices.SortStableFunc(entries, func(a, b Entry[R]) int {
		return cmp.Or(
			cmp.Compare(a.Phase.Rank(), b.Phase.Rank()),
			cmp.Compare(a.Order, b.Order),
			strings.Compare(a.Key, b.Key))
	})
}

// Refs returns the references of entries.
func Refs[R any](entries []Entry[R]) []string {
	refs := make([]string, len(entries))

	for index, entry := range entries {
		refs[index] = entry.Ref()
	}

	return refs
}

// ErrStop ends a workflow successfully without running the remaining steps.
var ErrStop = errors.New("stop the workflow")

// ErrNext tells Executor.Run that an external handler ran in this process and
// that the workflow continues with the next step.
var ErrNext = errors.New("continue the workflow")

// Executor runs planned workflows.
type Executor[R any] struct {
	// Bind gives a Go step its view of the run, for example the environment
	// of the remaining steps.
	Bind func(call *Call[R]) R
	// Start, when set, runs before each Go step that applies, for example
	// to print its title.
	Start func(call *Call[R], r R)
	// External runs an external handler. Unless it returns ErrNext, it is
	// responsible for the remaining steps.
	External func(call *Call[R]) error
}

// Call is one step of a running workflow.
type Call[R any] struct {
	Context context.Context
	Entry   Entry[R]
	// Rest holds the remaining steps.
	Rest []Entry[R]
	Args []string

	executor  *Executor[R]
	continued bool
}

// Continue runs the remaining steps with args before the step returns. The
// workflow ends when the step returns.
func (call *Call[R]) Continue(args []string) error {
	if call.continued {
		return errors.New("workflow: a step continued the workflow twice")
	}

	call.continued = true

	return call.executor.Run(call.Context, call.Rest, args)
}

// Run runs entries with args. A step that returns ErrStop ends the workflow
// successfully; any other error ends it with that error, and so does ctx
// when it is done.
func (executor *Executor[R]) Run(ctx context.Context, entries []Entry[R], args []string) error {
	for index, entry := range entries {
		// Once taito is interrupted, no further step starts.
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}

		call := &Call[R]{Context: ctx, Entry: entry, Rest: entries[index+1:], Args: args, executor: executor}

		var err error

		if entry.Step == nil {
			err = executor.External(call)

			if errors.Is(err, ErrNext) {
				continue
			}

			return err
		}

		r := executor.Bind(call)

		if !entry.Step.Applies(r) {
			continue
		}

		if executor.Start != nil {
			executor.Start(call, r)
		}

		err = entry.Step.Run(r)

		if errors.Is(err, ErrStop) {
			return nil
		}

		if err != nil || call.continued {
			return err
		}
	}

	return nil
}

// planPadding is the number of spaces between the columns of a plan.
const planPadding = 2

// WritePlan lists entries without running them, one step per line, with
// the columns aligned. The lines are styled where out is a terminal.
func WritePlan[R any](out io.Writer, command string, entries []Entry[R]) error {
	var text strings.Builder

	text.WriteString(ui.Strong.Render("Workflow "+command+":") + "\n")

	if len(entries) == 0 {
		text.WriteString(ui.Muted.Render("  (no steps)") + "\n")
	}

	rows := make([][]string, 0, len(entries))

	// The last cell of a row ends its line, so it widens no column.
	widths := make([]int, len(planTones))

	for index, entry := range entries {
		name, description := entry.Path, entry.Label

		if description == "" {
			description = "external handler"
		}

		if entry.Step != nil {
			name, description = entry.Step.Name, firstLine(entry.Step.Description)
		}

		row := []string{fmt.Sprintf("  %d.", index+1), fmt.Sprint(entry.Phase), entry.Plugin, name}

		if description != "" {
			row = append(row, description)
		}

		for column, cell := range row[:len(row)-1] {
			widths[column] = max(widths[column], ui.Width(cell)+planPadding)
		}

		rows = append(rows, row)
	}

	for _, row := range rows {
		for column, cell := range row {
			cell = planTones[column].Render(cell)

			if column < len(row)-1 {
				cell = ui.Pad(cell, widths[column])
			}

			text.WriteString(cell)
		}

		text.WriteString("\n")
	}

	_, err := io.WriteString(ui.Writer(out), text.String())

	return err
}

// planTones are the styles of the columns of a plan: the number and the
// phase of a step, its plugin, its name and its description.
var planTones = [...]ui.Tone{ui.Muted, ui.Muted, ui.Plain, ui.Accent, ui.Plain}

func firstLine(text string) string {
	line, _, _ := strings.Cut(text, "\n")
	return line
}
