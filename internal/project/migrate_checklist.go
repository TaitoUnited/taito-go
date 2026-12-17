package project

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/cliname"
)

// The kinds of checklist items, in the order of the checklist.
const (
	// ItemEdit is an edit of a project file that the migration could not
	// make itself. It leaves the checklist when the file no longer has
	// what the item names.
	ItemEdit = "edit"
	// ItemDecide is a setting of taito.yaml that the migration could not
	// derive, or derived with a guess. It leaves the checklist when it is
	// marked done in the checklist file.
	ItemDecide = "decide"
	// ItemDelete is a file of the Bash version to delete once the
	// migrated project is verified. It leaves the checklist when the file
	// is gone.
	ItemDelete = "delete"
)

// ChecklistItem is one thing that a person must still do after the
// migration.
type ChecklistItem struct {
	// ID identifies the item between runs, such as
	// edit:scripts/deploy.sh:taito_zone.
	ID string
	// Kind is ItemEdit, ItemDecide or ItemDelete.
	Kind string
	// Title says what to do, in one line.
	Title string
	// Uses are the places that the item is about.
	Uses []Use
	// Why tells why the migration could not do it.
	Why string
	// Do is the exact edit or command.
	Do string
	// Guide is the address of the section of the migration guide.
	Guide string
	// Done tells that the checklist file marks the item as done.
	Done bool
}

// Auto tells whether the item leaves the checklist by itself, when what
// it names is fixed, rather than by a mark in the checklist file.
func (item ChecklistItem) Auto() bool { return item.Kind != ItemDecide }

// ChecklistName is the checklist file of a migration, relative to the
// project. It is under .taito, which Git ignores in a migrated project.
const ChecklistName = IgnoredDirectory + "/migration-checklist.md"

// The sections of the migration guide that checklist items link to.
const (
	guideVariables  = MigrationGuide + "#a-file-reads-a-setting"
	guideCommands   = MigrationGuide + "#a-file-runs-a-command-of-the-bash-version"
	guideTasks      = MigrationGuide + "#tasks-from-packagejson"
	guideTerraform  = MigrationGuide + "#terraform-modules"
	guideKubernetes = MigrationGuide + "#kubernetes-and-helm"
	guideImages     = MigrationGuide + "#images"
	guideCI         = MigrationGuide + "#switch-the-ci-workflow"
	guideImageTag   = MigrationGuide + "#the-untested-image-tag"
	guideDelete     = MigrationGuide + "#delete-the-configuration-of-the-bash-version"
	guideDatabases  = MigrationGuide + "#databases"
	guideTests      = MigrationGuide + "#test-suites"
	guidePlugins    = MigrationGuide + "#bash-plugins-and-extensions"
	guideDocs       = MigrationGuide + "#documentation"
	guideContainers = MigrationGuide + "#containers-of-remote-environments"
	guideParts      = MigrationGuide + "#one-file-or-parts"
	// guideComposeServices is the section about compose.services.
	guideComposeServices = MigrationGuide + "#let-taitoyaml-configure-the-compose-services"
)

// checklist collects the items of a migration by ID.
type checklist struct {
	items map[string]ChecklistItem
}

// add adds an item, or the uses of item to the item with the same ID.
func (list *checklist) add(item ChecklistItem) {
	if list.items == nil {
		list.items = map[string]ChecklistItem{}
	}

	if existing, found := list.items[item.ID]; found {
		for _, use := range item.Uses {
			if !slices.Contains(existing.Uses, use) {
				existing.Uses = append(existing.Uses, use)
			}
		}

		list.items[item.ID] = existing

		return
	}

	list.items[item.ID] = item
}

// sorted returns the items in the order of the checklist: edits by file,
// then what to decide, then what to delete.
func (list checklist) sorted() []ChecklistItem {
	kinds := []string{ItemEdit, ItemDecide, ItemDelete}
	items := make([]ChecklistItem, 0, len(list.items))

	for _, item := range list.items {
		items = append(items, item)
	}

	first := func(item ChecklistItem) Use {
		if len(item.Uses) > 0 {
			return item.Uses[0]
		}

		return Use{}
	}

	slices.SortFunc(items, func(a, b ChecklistItem) int {
		return cmp.Or(
			cmp.Compare(slices.Index(kinds, a.Kind), slices.Index(kinds, b.Kind)),
			strings.Compare(first(a).File, first(b).File),
			cmp.Compare(first(a).Line, first(b).Line),
			strings.Compare(a.ID, b.ID),
		)
	})

	return items
}

var checklistMark = regexp.MustCompile(`(?m)^- \[([ xX])\] .*<!-- ([^ ]+) -->\s*$`)

// DoneItems reads the IDs of the items that a checklist file marks as
// done, with [x].
func DoneItems(file []byte) map[string]bool {
	done := map[string]bool{}

	for _, match := range checklistMark.FindAllSubmatch(file, -1) {
		if string(match[1]) != " " {
			done[string(match[2])] = true
		}
	}

	return done
}

// OpenItems returns the items that are not done.
func OpenItems(items []ChecklistItem) []ChecklistItem {
	return slices.DeleteFunc(
		slices.Clone(items),
		func(item ChecklistItem) bool { return item.Done },
	)
}

// ChecklistMarker is the first line of a checklist file, by which config
// migrate knows a file that it wrote and may replace.
const ChecklistMarker = "<!-- taito-go config migrate: generated checklist, replaced by the next run -->"

// IsChecklist tells whether data is a checklist file that config migrate
// wrote: one with the marker, or one of before the marker, which starts
// with the heading and has the sentence about being written again. A
// document that only has a similar heading is not one.
func IsChecklist(data []byte) bool {
	text := string(data)

	if strings.HasPrefix(text, ChecklistMarker+"\n") {
		return true
	}

	return strings.HasPrefix(text, "# Migration checklist\n") &&
		strings.Contains(text, "config migrate --check` writes this file again")
}

// ChecklistMarkdown renders the checklist file: a task list in Markdown,
// each item with its ID in a comment, by which the next run finds the
// items that are marked as done.
func ChecklistMarkdown(items []ChecklistItem) []byte {
	var text strings.Builder

	open := len(OpenItems(items))

	text.WriteString(ChecklistMarker + "\n# Migration checklist\n\n")
	fmt.Fprintf(&text, "What is left of the migration to Taito Go: "+
		"%d of %d items are open.\n", open, len(items))
	text.WriteString("`" + cliname.Command + " config migrate --check` writes this file again. " +
		"An item about a file leaves the list when the\nfile is fixed. An item under " +
		"\"Decide\" leaves it when you mark it as done here: replace `[ ]` with `[x]`.\n" +
		"Guide: " + MigrationGuide + "\n")

	titles := map[string]string{
		ItemEdit:   "Edit",
		ItemDecide: "Decide",
		ItemDelete: "Delete after verifying",
	}
	kind, number := "", 0

	for _, item := range items {
		if item.Kind != kind {
			kind = item.Kind
			text.WriteString("\n## " + titles[kind] + "\n\n")
		}

		number++
		mark := " "

		if item.Done {
			mark = "x"
		}

		fmt.Fprintf(&text, "- [%s] %d. %s <!-- %s -->\n", mark, number, item.Title, item.ID)

		for _, use := range item.Uses {
			fmt.Fprintf(
				&text,
				"  - `%s:%d` `%s`\n",
				use.File,
				use.Line,
				shorten(MaskCredentials(use.Text), 120),
			)
		}

		if item.Why != "" {
			text.WriteString("  - Why: " + item.Why + "\n")
		}

		if item.Do != "" {
			text.WriteString("  - Do: " + item.Do + "\n")
		}

		if item.Guide != "" {
			text.WriteString("  - Guide: " + item.Guide + "\n")
		}
	}

	if len(items) == 0 {
		text.WriteString("\nNothing is left.\n")
	}

	return []byte(text.String())
}

// shorten cuts text to limit characters, for a line of a report.
func shorten(text string, limit int) string {
	text = strings.ReplaceAll(text, "`", "'")

	if len(text) <= limit {
		return text
	}

	return text[:limit-3] + "..."
}
