package bridge

import (
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/workflow"
)

// goStep is a step of a built-in plugin, implemented in Go.
type goStep = workflow.Step[nativeStep]

type planEntry = workflow.Entry[nativeStep]

// commandStep adds a step to the workflow of a command. Hooks have no
// command.
type commandStep struct {
	command string
	step    goStep
}

// newStep is a main step of command.
func newStep(
	command, plugin, name string,
	order int,
	description string,
	run nativeHandler,
) commandStep {
	return commandStep{
		command,
		goStep{Plugin: plugin, Name: name, Order: order, Description: description, Run: run},
	}
}

// when makes the step apply only when applies reports true.
func (added commandStep) when(applies func(nativeStep) bool) commandStep {
	added.step.When = applies
	return added
}

// builtinSteps holds the Go steps of the built-in plugins. It is set in
// init because step conditions look up other steps (applicableHandlers).
var builtinSteps *workflow.Registry[nativeStep]

func init() {
	builtinSteps = newBuiltinSteps()
}

func newBuiltinSteps() *workflow.Registry[nativeStep] {
	registry := &workflow.Registry[nativeStep]{}
	registry.Add("", middlewareSteps()...)

	for _, added := range slices.Concat(secretSteps(), cloudSteps(), environmentSteps(), commandSteps()) {
		registry.Add(added.command, added.step)
	}

	return registry
}

// legacyFile is the name of the handler file that a step replaces, relative
// to its plugin directory. It orders the step among handler files of the
// same number.
func legacyFile(command string, step goStep) string {
	switch step.Phase {
	case workflow.Before:
		return fmt.Sprintf("hooks/pre-%02d", step.Order)
	case workflow.After:
		return fmt.Sprintf("hooks/post-%02d", step.Order)
	default:
		return fmt.Sprintf("%s-%02d", command, step.Order)
	}
}

// NativeHandlers lists the built-in handler files that Go steps replace,
// relative to the built-in plugin directory.
func NativeHandlers() []string {
	var names []string

	builtinSteps.Each(func(command string, step goStep) {
		names = append(names, step.Plugin+"/"+legacyFile(command, step))
	})
	slices.Sort(names)
	// Several steps can replace one hook file.
	return slices.Compact(names)
}

// externalEntry plans a handler file.
func externalEntry(file string) planEntry {
	plugin, hook := chainPlugin(file)
	phase := workflow.Main
	base := filepath.Base(file)

	switch {
	case hook && strings.HasPrefix(base, "pre-"):
		phase = workflow.Before
	case hook:
		phase = workflow.After
	}

	order, err := strconv.Atoi(base[max(len(base)-2, 0):])

	if err != nil {
		// Handler files are numbered; anything else runs last.
		order = 100
	}

	return workflow.External[nativeStep](file, filepath.Base(plugin), phase, order)
}

// resolveChain turns the references of a planned chain back into steps.
func resolveChain(command string, refs []string) ([]planEntry, error) {
	entries := make([]planEntry, 0, len(refs))

	for _, ref := range refs {
		if strings.HasPrefix(ref, extensionPrefix) {
			entry, err := resolveExtension(ref)

			if err != nil {
				return nil, err
			}

			entries = append(entries, entry)

			continue
		}

		if !strings.HasPrefix(ref, workflow.RefPrefix) {
			entries = append(entries, externalEntry(ref))
			continue
		}

		step, ok := builtinSteps.Lookup(command, ref)

		if !ok {
			return nil, fmt.Errorf("unknown workflow step %s of command %q", ref, command)
		}

		entries = append(entries, workflow.Go(step, ""))
	}

	return entries, nil
}

// applicableHandlers returns the built-in steps among the handlers of the
// command that apply now, and the other handlers: extension steps and
// handler files, whose conditions are not known here.
func (step nativeStep) applicableHandlers() (steps []goStep, others []string) {
	command := step.getenv("taito_command")

	for _, ref := range strings.Fields(step.getenv("taito_commands_only_chain")) {
		registered, ok := builtinSteps.Lookup(command, ref)

		switch {
		case !ok:
			others = append(others, ref)
		case registered.Applies(step):
			steps = append(steps, registered)
		}
	}

	return steps, others
}
