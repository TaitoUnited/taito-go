package plugins

import (
	"slices"
	"strings"
)

// Entry is a step of a workflow with the plugin steps placed in it: a step
// of the workflow by its index, or a plugin step.
type Entry struct {
	// Step is the index of the workflow step, or -1 for a plugin step.
	Step int
	Item Item
}

// Plugin reports whether the entry is a plugin step.
func (entry Entry) Plugin() bool { return entry.Step < 0 }

// StepName is the name of a step of a deployment workflow, by which
// plugin steps are anchored to it: KIND.NAME, such as terraform.app,
// helm.app, compose.up or task.migrate.
func StepName(kind, name string) string { return kind + "." + name }

// Place puts plugin steps among the steps of a workflow, whose names are
// those of StepName, in the order of items. A step with after goes after
// the last step that its anchor matches, and after the plugin steps
// placed there before it; a step with before goes before the first one. An
// anchor matches a workflow step by its name or by its kind alone, such as
// helm for every Helm step, and a plugin step by NAME or PLUGIN/NAME. A
// step without an anchor runs last, after the steps of the workflow and
// the plugin steps anchored to them, so it cannot be an anchor. Place
// returns the steps in order, and the plugin steps whose anchor matches no
// step of the workflow, which do not run in it.
func Place(names []string, items []Item) (entries []Entry, skipped []Item) {
	entries = make([]Entry, len(names))

	for index := range names {
		entries[index] = Entry{Step: index}
	}

	matches := func(entry Entry, anchor string) bool {
		if entry.Plugin() {
			return anchor == entry.Item.Name || anchor == entry.Item.Ref()
		}

		name := names[entry.Step]
		kind, _, _ := strings.Cut(name, ".")

		return anchor == name || anchor == kind
	}

	var last []Entry

	for _, item := range items {
		anchor := item.After + item.Before

		if anchor == "" {
			last = append(last, Entry{Step: -1, Item: item})
			continue
		}

		first := slices.IndexFunc(entries, func(entry Entry) bool { return matches(entry, anchor) })

		if first < 0 {
			skipped = append(skipped, item)
			continue
		}

		position := first

		if item.After != "" {
			for index, entry := range entries {
				if matches(entry, anchor) {
					position = index + 1
				}
			}

			// Steps anchored after the same step keep their order.
			for position < len(entries) && entries[position].Plugin() {
				position++
			}
		}

		entries = slices.Insert(entries, position, Entry{Step: -1, Item: item})
	}

	return append(entries, last...), skipped
}
