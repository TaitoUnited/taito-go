package bridge

import (
	"maps"
	"os"
	"slices"
	"strings"
)

// chainState holds the values that the steps of a chain pass on to later
// steps, such as generated secret values and flags like
// taito_secrets_retrieved. Go steps read and write it instead of the process
// environment. Bash handlers and the commands that steps run receive it as
// environment variables, so a handler that continues the chain in a child
// process hands the state on.
//
// Variables for external tools, such as AWS_PROFILE, stay in the process
// environment, because the clients of those tools do not see the state.
type chainState struct {
	values map[string]string
	// passwords holds the passwords that the user typed, by account, so
	// that the chain asks each once. They are not passed on as variables.
	passwords map[string]string
}

func newChainState() *chainState {
	return &chainState{values: map[string]string{}, passwords: map[string]string{}}
}

func (state *chainState) lookup(name string) (string, bool) {
	if state == nil {
		return "", false
	}

	value, ok := state.values[name]

	return value, ok
}

// environ returns the state as NAME=VALUE entries, sorted by name.
func (state *chainState) environ() []string {
	if state == nil {
		return nil
	}

	return environEntries(state.values)
}

// environEntries returns values as NAME=VALUE entries, sorted by name.
func environEntries(values map[string]string) []string {
	entries := make([]string, 0, len(values))

	for _, name := range slices.Sorted(maps.Keys(values)) {
		entries = append(entries, name+"="+values[name])
	}

	return entries
}

// environValues are the values of NAME=VALUE entries. Later entries win.
func environValues(entries []string) map[string]string {
	values := make(map[string]string, len(entries))

	for _, entry := range entries {
		if name, value, ok := strings.Cut(entry, "="); ok {
			values[name] = value
		}
	}

	return values
}

// set passes a value on to the later steps. Steps created outside a chain,
// such as the provider commands that Bash helpers call, have no state and
// set the process environment instead.
func (step nativeStep) set(name, value string) {
	if step.state == nil {
		setenv(name, value)
		return
	}

	step.state.values[name] = value
}

// variables returns the state of the chain and the chain variables of the
// step, for the commands that the step runs. Later entries win, so the
// chain variables take precedence as they do in lookups.
func (step nativeStep) variables() []string {
	return slices.Concat(step.state.environ(), step.environment)
}

// environ returns the environment of the step: the process environment with
// the state of the chain and the chain variables of the step.
func (step nativeStep) environ() []string {
	merged := map[string]string{}

	var names []string

	for _, entries := range [][]string{os.Environ(), step.state.environ(), step.environment} {
		for _, entry := range entries {
			name, value, _ := strings.Cut(entry, "=")

			if _, seen := merged[name]; !seen {
				names = append(names, name)
			}

			merged[name] = value
		}
	}

	entries := make([]string, len(names))

	for index, name := range names {
		entries[index] = name + "=" + merged[name]
	}

	return entries
}

// exporting returns step with the NAME=VALUE entries set for it and
// exported to the commands that it runs, like a Bash export.
func (step nativeStep) exporting(entries ...string) nativeStep {
	if len(entries) == 0 {
		return step
	}

	step = step.withValues(environValues(entries))
	step.environment = slices.Concat(step.environment, entries)

	return step
}

// environLookup looks variables up in NAME=VALUE entries. Later entries
// win.
func environLookup(entries []string) func(string) (string, bool) {
	values := environValues(entries)

	return func(name string) (string, bool) {
		value, ok := values[name]
		return value, ok
	}
}
