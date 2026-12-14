package cli

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/ui"
)

// migrationResult is what config migrate did, for its report.
type migrationResult struct {
	source, target string
	migration      project.Migration
	options        migrateOptions
	// written tells that taito.yaml was written.
	written bool
	// lost tells that --write refused to lose the environments that
	// taito-config.sh sets up by name.
	lost bool
	// edited tells that the edits of the project files were made, kept
	// that an existing taito.yaml was left as it is, and checklist where
	// the checklist file is.
	edited, kept bool
	checklist    string
}

// migrationReport describes a migration in the order that its reader
// acts on it: a header, the notes to review, where the other settings
// went, and the next steps. tree draws the header as a tree, for a
// terminal. verbose lists the settings that a counted note stands for,
// and shows the whole message of a note that the report shortens.
func migrationReport(result migrationResult, tree, verbose bool) []ui.Block {
	migration := result.migration
	counts := map[string]int{}

	for _, note := range migration.Notes {
		counts[note.Kind] += max(len(note.Names), 1)
	}

	header := &ui.Fields{Tree: tree, Wrap: true}
	header.Heading("Migrated " + project.LegacyConfigName)
	header.Add("Source", result.source)

	switch {
	case result.written:
		header.Toned(ui.Good, project.ConfigName, result.target)
		header.Add(
			"Read by",
			"the Go version and its compatibility runtime; Taito CLI 1.x and the "+
				"taito-cli CI images still read "+project.LegacyConfigName,
		)
	case !result.options.write:
		header.Add(project.ConfigName, "not written: printed to stdout; pass --write to write it")
	case migration.Problem != nil:
		header.Toned(
			ui.Bad,
			project.ConfigName,
			"not written: the converted configuration does not load",
		)
	default:
		header.Toned(
			ui.Warn,
			project.ConfigName,
			"not written: environments set up by name would stop working",
		)
	}

	header.Add("Environments", strings.Join(migration.Environments, ", "))

	if len(migration.Patterns) > 0 {
		header.Add("Patterns", strings.Join(migration.Patterns, ", "))
	}

	header.Add("Settings", fmt.Sprintf("%d mapped, %d kept, %d dropped, %d to review",
		counts[project.NoteMapped], counts[project.NoteKept], counts[project.NoteDropped],
		counts[project.NoteReview]))
	header.Add("legacy.variables", fmt.Sprintf("%d settings", migration.Variables))

	blocks := []ui.Block{header}

	if migration.Problem != nil {
		blocks = append(blocks, ui.Text(""), ui.Entries{Tone: ui.Bad, Items: []ui.Entry{{
			Title: "Error: the converted configuration does not load",
			Body:  []ui.Paragraph{{Text: migration.Problem.Error()}},
		}}})
	}

	if len(migration.Lost) > 0 {
		blocks = append(blocks, ui.Text(""), ui.Entries{Tone: ui.Warn, Items: []ui.Entry{{
			Title: "Warning: environments set up by name would stop working",
			Body: []ui.Paragraph{{Text: strings.Join(migration.Lost, ", ") +
				" set up environments by name that the migration could not convert to patterns; " +
				"see the review notes."}},
		}}})
	}

	if review := reviewEntries(migration.Notes, verbose); len(review) > 0 {
		blocks = append(blocks,
			ui.Text(""),
			ui.Heading(fmt.Sprintf("Review (%d)", counts[project.NoteReview])),
			ui.Entries{Tone: ui.Warn, Items: review},
		)
	}

	titles := []struct{ kind, title string }{
		{project.NoteMapped, "Mapped to typed sections"},
		{project.NoteKept, "Kept in legacy.variables"},
		{project.NoteDropped, "Dropped"},
	}

	for _, kind := range titles {
		fields, counted := noteFields(migration, kind.kind, verbose)

		if fields.Empty() {
			continue
		}

		blocks = append(blocks,
			ui.Text(""),
			ui.Heading(fmt.Sprintf("%s (%d)", kind.title, counts[kind.kind])),
			fields,
		)

		if counted && !verbose {
			blocks = append(blocks, ui.Paragraph{
				Text: "--verbose lists the settings behind each count.",
				Tone: ui.Muted,
			})
		}
	}

	return append(blocks, ui.Text(""), ui.Heading("Next steps"), migrationSteps(result))
}

// reviewEntries are the review notes, each with its environments in the
// title, its summary or message, and the section of the guide that
// explains it. verbose shows the message of a summarized note instead.
func reviewEntries(notes []project.MigrationNote, verbose bool) []ui.Entry {
	var entries []ui.Entry

	for _, note := range notes {
		if note.Kind != project.NoteReview {
			continue
		}

		title := note.Subject

		if len(note.Environments) > 0 {
			title += " (" + strings.Join(note.Environments, ", ") + ")"
		}

		text := cmp.Or(note.Summary, sentence(note.Message))

		if verbose {
			text = sentence(note.Message)
		}

		body := []ui.Paragraph{{Text: text}}

		if note.Guide != "" {
			body = append(body, ui.Paragraph{Text: note.Guide, Tone: ui.Muted})
		}

		entries = append(entries, ui.Entry{Title: title, Body: body})
	}

	return entries
}

// sentence starts text with a capital letter and ends it with a full
// stop, unless it starts with a name, such as taito_secrets.
func sentence(text string) string {
	first, _, _ := strings.Cut(text, " ")

	if first != "" && first[0] >= 'a' && first[0] <= 'z' &&
		!strings.ContainsAny(first, "_.-/$") && first != "taito-go" {
		text = strings.ToUpper(text[:1]) + text[1:]
	}

	if !strings.HasSuffix(text, ".") {
		text += "."
	}

	return text
}

// noteRow is a line of noteFields: the subjects whose notes say the same,
// and what they say in each environment.
type noteRow struct {
	subjects []string
	variants []noteVariant
	names    []string
}

// noteVariant is what the notes of a subject say in some environments: a
// summary, or the message, and the messages that the summary stands for,
// which verbose shows instead.
type noteVariant struct {
	text         string
	all          bool
	environments []string
	messages     []string
}

// noteFields lists the notes of a kind of a migration by subject, with the notes that
// say the same in different environments on one line and the subjects
// whose notes say the same on one line. It also tells whether a line
// counts settings, which verbose lists.
func noteFields(migration project.Migration, kind string, verbose bool) (*ui.Fields, bool) {
	var rows []*noteRow

	counted := false

	for _, note := range migration.Notes {
		if note.Kind != kind {
			continue
		}

		index := -1

		if len(note.Names) == 0 {
			index = slices.IndexFunc(rows, func(row *noteRow) bool {
				return row.names == nil && row.subjects[0] == note.Subject
			})
		} else {
			counted = true
		}

		if index < 0 {
			index = len(rows)
			rows = append(rows, &noteRow{subjects: []string{note.Subject}, names: note.Names})
		}

		rows[index].add(note, migration.Environments)
	}

	// The subjects whose notes say the same share a line.
	var merged []*noteRow

	for _, row := range rows {
		index := slices.IndexFunc(merged, func(other *noteRow) bool {
			return row.names == nil && other.names == nil &&
				slices.Equal(other.lines(false), row.lines(false))
		})

		if index < 0 {
			merged = append(merged, row)
		} else {
			merged[index].subjects = append(merged[index].subjects, row.subjects...)
		}
	}

	fields := &ui.Fields{Wrap: true}

	for _, row := range merged {
		lines := row.lines(verbose)

		if verbose && len(row.names) > 0 {
			lines = append(lines, strings.Join(row.names, " "))
		}

		fields.Add(strings.Join(row.subjects, ", "), strings.Join(lines, "\n"))
	}

	return fields, counted
}

// add adds what note says to the row, of a migration of environments.
func (row *noteRow) add(note project.MigrationNote, environments []string) {
	text := cmp.Or(note.Summary, note.Message)
	index := slices.IndexFunc(row.variants, func(variant noteVariant) bool {
		return variant.text == text
	})

	if index < 0 {
		index = len(row.variants)
		row.variants = append(row.variants, noteVariant{text: text})
	}

	variant := &row.variants[index]
	variant.all = variant.all || len(note.Environments) == 0

	for _, environment := range note.Environments {
		if !slices.Contains(variant.environments, environment) {
			variant.environments = append(variant.environments, environment)
		}
	}

	slices.Sort(variant.environments)

	// Notes that differ by environment may say the same in all of them.
	variant.all = variant.all || len(environments) > 0 && !slices.ContainsFunc(
		environments,
		func(environment string) bool { return !slices.Contains(variant.environments, environment) },
	)

	if note.Summary != "" && note.Summary != note.Message {
		variant.messages = append(variant.messages, inEnvironments(note.Environments, note.Message))
	}
}

// lines are what the notes of the row say, a line for each variant, or
// with verbose the messages that its summary stands for.
func (row *noteRow) lines(verbose bool) []string {
	var lines []string

	for _, variant := range row.variants {
		environments := variant.environments

		if variant.all {
			environments = nil
		}

		if verbose && len(variant.messages) > 0 {
			lines = append(lines, variant.messages...)
		} else {
			lines = append(lines, inEnvironments(environments, variant.text))
		}
	}

	return lines
}

// inEnvironments starts text with the environments that it applies to,
// if not all.
func inEnvironments(environments []string, text string) string {
	if len(environments) == 0 {
		return text
	}

	return strings.Join(environments, ", ") + ": " + text
}

// migrationSteps are the next steps after a migration: review the notes,
// write or check taito.yaml, and the section of the guide to go on with.
func migrationSteps(result migrationResult) ui.Block {
	migration := result.migration

	var steps []string

	if slices.ContainsFunc(migration.Notes, func(note project.MigrationNote) bool {
		return note.Kind == project.NoteReview
	}) {
		steps = append(steps, "Work through the review notes above.")
	}

	environment := project.LocalEnvironment

	for _, name := range migration.Environments {
		if name != project.LocalEnvironment {
			environment = name
			break
		}
	}

	check := fmt.Sprintf("%s config validate, then %s config explain --env %s",
		rootName, rootName, environment)

	switch {
	case migration.Problem != nil:
		steps = append(
			steps,
			"Fix what the error above names, in "+project.LegacyConfigName+
				" or in the draft on stdout.",
			"Read the guide: "+project.MigrationGuide+"#phase-1-convert-the-configuration",
		)
	case result.lost:
		steps = append(
			steps,
			"Write the patterns by hand, or write "+project.ConfigName+" anyway: "+
				migrateCommandLine(result.options, "--accept-lost-environments"),
			"Read the guide: "+project.MigrationGuide+"#environments-set-up-by-name",
		)
	case result.written:
		steps = append(
			steps,
			"Check "+project.ConfigName+": "+check,
			"Check that the 1.x commands still work: "+project.MigrationGuide+
				"#phase-2-check-the-taito-cli-1x-commands",
		)
	default:
		write := migrateCommandLine(result.options)

		if len(migration.Lost) > 0 {
			write = migrateCommandLine(result.options, "--accept-lost-environments")
		}

		steps = append(
			steps,
			"Write "+project.ConfigName+": "+write,
			"Check it: "+check,
			"Read the guide: "+project.MigrationGuide+"#phase-1-convert-the-configuration",
		)
	}

	return ui.Numbered(steps...)
}

// migrateCommandLine is the config migrate command that writes taito.yaml
// with the options of this one, and extra.
func migrateCommandLine(options migrateOptions, extra ...string) string {
	line := []string{rootName, "config", "migrate"}

	if options.file != "" {
		line = append(line, "--file", options.file)
	}

	if len(options.environments) > 0 {
		line = append(line, "--env", strings.Join(options.environments, ","))
	}

	if options.alone {
		line = append(line, "--no-user-config")
	}

	if options.templatePatterns {
		line = append(line, "--include-template-patterns")
	}

	line = append(line, "--write")

	if options.force {
		line = append(line, "--force")
	}

	return strings.Join(append(line, extra...), " ")
}

// userDefaultsReport describes the draft of ~/.taito/defaults.yaml: the
// source, where the draft went, and what becomes of each group of the
// settings of ~/.taito/taito-config.sh.
func userDefaultsReport(
	legacy, target string,
	settings int,
	groups []project.UserDefaultsGroup,
	written, tree bool,
) []ui.Block {
	header := &ui.Fields{Tree: tree, Wrap: true}
	header.Heading("Drafted the user defaults")
	header.Add("Source", legacy)

	if written {
		header.Toned(ui.Good, project.UserDefaultsName, target)
	} else {
		header.Add(
			project.UserDefaultsName,
			"not written: printed to stdout; pass --write to write it",
		)
	}

	header.Add(
		"Settings",
		fmt.Sprintf("%d, none of which has a setting of the user defaults", settings),
	)

	blocks := []ui.Block{header}

	if len(groups) > 0 {
		entries := ui.Entries{}

		for _, group := range groups {
			entries.Items = append(entries.Items, ui.Entry{
				Title: fmt.Sprintf("%s (%d)", group.Title, len(group.Names)),
				Body: []ui.Paragraph{
					{Text: group.Action},
					{Text: strings.Join(group.Names, " "), Tone: ui.Muted},
				},
			})
		}

		blocks = append(blocks, ui.Text(""), ui.Heading("Not carried over"), entries)
	}

	validate := rootName + " config validate --defaults " + target
	steps := []string{
		"Add the settings that every project of yours shares.",
		"Check the file: " + validate,
	}

	if !written {
		steps = []string{
			"Write " + project.UserDefaultsName + ": " + rootName + " config migrate --user-defaults --write",
			"Add the settings that every project of yours shares, and check the file: " + validate,
		}
	}

	return append(blocks, ui.Text(""), ui.Heading("Next steps"), ui.Numbered(steps...))
}
