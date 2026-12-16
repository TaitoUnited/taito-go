package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	taitogo "github.com/TaitoUnited/taito-go"
	"github.com/TaitoUnited/taito-go/internal/fsutil"
	"github.com/TaitoUnited/taito-go/internal/migration"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/ui"
)

// toolsImageVersion is the version of the taito-tools image that a
// migration writes to CI workflows: that of this release, or for a build
// that is not one, of the newest release in the release notes, so that the
// image exists.
func toolsImageVersion() string {
	if releaseVersionPattern.MatchString(runtimeVersion) {
		return runtimeVersion
	}

	// The newest release that the embedded release notes name.
	if match := changelogVersion.FindSubmatch(taitogo.Changelog); match != nil {
		return string(match[1])
	}

	return "1.0.0"
}

// changelogVersion matches the heading of the first release in
// CHANGELOG.md.
var changelogVersion = regexp.MustCompile(`(?m)^## (\d+\.\d+\.\d+(?:-[0-9A-Za-z.]+)?)\s*$`)

// knownCommand tells whether the words name a command of the long form,
// such as database import.
func knownCommand(words []string) bool {
	command, rest, err := newRoot(&App{}).Find(words)

	return err == nil && len(rest) == 0 && command.Name() == words[len(words)-1]
}

// workTree tells whether directory is in a Git work tree, and lists the
// files with changes that are not committed, as git status prints them.
func (app *App) workTree(ctx context.Context, directory string) (bool, []string) {
	command := process.New(directory, "git", "status", "--porcelain", "--untracked-files=normal")
	command.Label = "git status"
	output, err := untraced(app.Runner).Output(ctx, command, nil)

	if err != nil {
		return false, nil
	}

	var changed []string

	for line := range strings.Lines(string(output)) {
		if line = strings.TrimRight(line, "\r\n"); line != "" {
			changed = append(changed, line)
		}
	}

	return true, changed
}

// checkWorkTree refuses to change project files outside a Git work tree,
// or in one with changes that are not committed: the commit before the
// migration is how it is undone, and its diff is how it is reviewed.
func (app *App) checkWorkTree(ctx context.Context, directory string) error {
	tree, changed := app.workTree(ctx, directory)

	switch {
	case !tree:
		return fmt.Errorf(
			"%s is not in a Git work tree: --write changes project files, and Git is how you review "+
				"and undo the changes. Run 'git init' and commit the project first, or pass "+
				"--allow-dirty to write anyway",
			directory,
		)
	case len(changed) > 0:
		shown := changed

		if len(shown) > 5 {
			shown = append(slices.Clone(shown[:5]), fmt.Sprintf("and %d more", len(changed)-5))
		}

		return fmt.Errorf(
			"the work tree has changes that are not committed:\n  %s\n--write changes project files, "+
				"and a clean work tree is how you review and undo the changes. Commit or stash them "+
				"first, or pass --allow-dirty to write anyway",
			strings.Join(shown, "\n  "),
		)
	}

	return nil
}

// hasLegacySection tells whether the taito.yaml at path has a legacy
// section, which earlier previews wrote and this version refuses.
func hasLegacySection(path string) bool {
	data, err := os.ReadFile(path)

	if err != nil {
		return false
	}

	var sections map[string]yaml.Node

	return yaml.Unmarshal(data, &sections) == nil && sections["legacy"].Kind != 0
}

// bashLeftovers warns about what is left of the Bash version in a
// project with a taito.yaml: taito-config.sh, which nothing reads.
func bashLeftovers(file project.File) []string {
	var warnings []string

	directory := filepath.Dir(file.Path)

	if _, err := os.Stat(filepath.Join(directory, project.LegacyConfigName)); err == nil {
		warnings = append(warnings, fmt.Sprintf(
			"%s, the configuration of Taito CLI (Bash), is still here and nothing reads it: finish the "+
				"migration with '%s config migrate --check', then delete it as the checklist tells (%s)",
			project.LegacyConfigName,
			rootName,
			project.MigrationGuide+"#delete-the-configuration-of-the-bash-version",
		))
	}

	return warnings
}

// checklistPath is where the checklist of the project in directory goes.
func checklistPath(directory string, options migrateOptions) string {
	if options.checklist != "" {
		return options.checklist
	}

	return filepath.Join(directory, filepath.FromSlash(project.ChecklistName))
}

// markDone marks the items that the checklist file at path marks as done.
func markDone(path string, items []project.ChecklistItem) []project.ChecklistItem {
	data, err := os.ReadFile(path)

	if err != nil {
		return items
	}

	done := project.DoneItems(data)

	for index, item := range items {
		items[index].Done = !item.Auto() && done[item.ID]
	}

	return items
}

// withoutSettled leaves out the items that the taito.yaml at target has
// settled since the migration wrote it: an input variable of a Terraform
// module that every environment with the module now sets.
func withoutSettled(target string, items []project.ChecklistItem) []project.ChecklistItem {
	file, err := project.LoadFile(target)

	if err != nil || file.Validate() != nil {
		return items
	}

	return slices.DeleteFunc(slices.Clone(items), func(item project.ChecklistItem) bool {
		rest, found := strings.CutPrefix(item.ID, "terraform-input:")
		module, variable, valid := strings.Cut(rest, ":")

		if !found || !valid {
			return false
		}

		for _, sample := range file.Samples("") {
			config, err := file.Resolve(sample.Name)

			if err != nil {
				return false
			}

			if settings, has := config.Deployments.Terraform[module]; has {
				if _, set := settings.Variables[variable]; !set {
					return false
				}
			}
		}

		return true
	})
}

// checkChecklistPath refuses a path that the checklist must not be
// written to: a file that is there and that config migrate did not write,
// such as taito.yaml given by mistake to --checklist or notes with a
// similar heading, and a path that leaves its directory through a
// symbolic link, such as a .taito that links elsewhere. It runs before
// the migration writes its first file.
func checkChecklistPath(path string) error {
	switch existing, err := os.ReadFile(path); {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return fmt.Errorf("read %s, where the checklist goes: %w", path, err)
	case !project.IsChecklist(existing):
		return fmt.Errorf(
			"%s exists and is not a checklist that config migrate wrote; "+
				"give --checklist another file",
			path,
		)
	}

	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s is a symbolic link; give --checklist a file", path)
	}

	// The directories of the default path, from the file up, and the one
	// directory of another path.
	directory := filepath.Dir(path)

	for range strings.Count(project.ChecklistName, "/") {
		if info, err := os.Lstat(directory); err == nil && info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf(
				"%s is a symbolic link, so the checklist would be written elsewhere; "+
					"give --checklist a file",
				directory,
			)
		}

		if !strings.HasSuffix(
			filepath.ToSlash(path), "/"+project.ChecklistName,
		) {
			break
		}

		directory = filepath.Dir(directory)
	}

	return nil
}

// writeChecklist writes the checklist file, where checkChecklistPath
// allows it.
func writeChecklist(path string, items []project.ChecklistItem) error {
	if err := checkChecklistPath(path); err != nil {
		return err
	}

	return fsutil.WriteAtomic(path, 0o600, func(out io.Writer) error {
		_, err := out.Write(project.ChecklistMarkdown(items))
		return err
	})
}

// migrateProject converts the project of the taito-config.sh at path to a
// taito.yaml that the Go version reads alone, edits the project files that
// it can, and reports the rest as a checklist.
func (app *App) migrateProject(
	ctx context.Context,
	options migrateOptions,
	evaluator project.LegacyEvaluator,
	path, target string,
) error {
	directory := filepath.Dir(path)
	_, statErr := os.Stat(target)
	exists := statErr == nil

	if options.write && !options.allowDirty && !options.check {
		if err := app.checkWorkTree(ctx, directory); err != nil {
			return err
		}
	}

	if options.write && exists && !options.force && hasLegacySection(target) {
		return fmt.Errorf(
			"%s has a legacy section, which this version does not support; "+
				"use --force to replace the file",
			target,
		)
	}

	migrated, err := project.MigrateLegacy(ctx, evaluator, project.MigrateOptions{
		Environments:     options.environments,
		TemplatePatterns: options.templatePatterns,
		KnownCommand:     knownCommand,
		ToolsVersion:     toolsImageVersion(),
	})

	if err != nil {
		return err
	}

	list := checklistPath(directory, options)

	// Before anything is written: a refused checklist must not leave a
	// taito.yaml and edited project files behind.
	if options.write || options.check {
		if err := checkChecklistPath(list); err != nil {
			return err
		}
	}

	if exists && (!options.write || !options.force) {
		migrated.Checklist = withoutSettled(target, migrated.Checklist)
	}

	migrated.Checklist = markDone(list, migrated.Checklist)

	if options.check {
		return app.checkMigration(ctx, options, evaluator, migrated, target, list)
	}

	lost := len(migrated.Lost) > 0 && !options.acceptLost
	result := migrationResult{
		source:    path,
		target:    target,
		migration: migrated,
		options:   options,
		lost:      options.write && lost && migrated.Problem == nil,
		checklist: list,
		kept:      exists && !options.force,
	}

	switch {
	case !options.write:
		// With --force the preview is of what --write --force would
		// write over the file that exists.
		if !result.kept {
			_, err = app.Stdout.Write(migrated.YAML)
		}
	case migrated.Problem != nil || lost:
	default:
		if !result.kept {
			err = fsutil.WriteAtomic(target, 0o644, func(out io.Writer) error {
				_, err := out.Write(migrated.YAML)
				return err
			})
			result.written = err == nil
		}

		if err == nil {
			err = project.ApplyEdits(directory, migrated.Edits)
			result.edited = err == nil
		}

		if err == nil {
			err = writeChecklist(list, migrated.Checklist)
		}
	}

	report := cleanMigrationReport(result, ui.Terminal(app.Stderr), app.verbose)

	if writeErr := ui.Write(app.Stderr, report...); err == nil {
		err = writeErr
	}

	switch {
	case err != nil:
	case migrated.Problem != nil:
		err = errors.New("the converted configuration needs review")
	case options.write && lost:
		err = fmt.Errorf(
			"%s not written: the environments that %s set up by name would stop working; "+
				"pass --accept-lost-environments to write it anyway",
			target,
			strings.Join(migrated.Lost, ", "),
		)
	}

	return err
}

// checkMigration compares what the taito.yaml at target gives the
// readers of the project with what taito-config.sh gave them, for every
// environment and a sample of every pattern, prints the differences and
// the open checklist items, and writes the checklist file.
func (app *App) checkMigration(
	ctx context.Context,
	options migrateOptions,
	evaluator project.LegacyEvaluator,
	migrated project.Migration,
	target, list string,
) error {
	file, err := project.LoadFile(target)

	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%s does not exist yet: run '%s' first", target,
				migrateCommandLine(options))
		}

		return err
	}

	if err := file.Validate(); err != nil {
		return err
	}

	result := migration.Result{}

	var skipped []string

	samples := file.Samples("")

	// Local is an environment without an entry too: then it is the base.
	if !slices.ContainsFunc(samples, func(sample project.Sample) bool {
		return sample.Name == project.LocalEnvironment
	}) {
		samples = append([]project.Sample{
			{Name: project.LocalEnvironment, Entry: project.LocalEnvironment},
		}, samples...)
	}

	// The environments of taito-config.sh, to find the ones that
	// taito.yaml does not have.
	var before []string

	for _, sample := range samples {
		if len(options.environments) > 0 && !slices.Contains(options.environments, sample.Entry) &&
			sample.Entry != project.LocalEnvironment {
			continue
		}

		config, err := file.Resolve(sample.Name)

		if err != nil {
			return err
		}

		run, err := evaluator.Evaluate(ctx, sample.Name)

		if err != nil {
			skipped = append(skipped, sample.Name+": "+firstLine(err.Error()))
			continue
		}

		migration.Environment(&result, config, run.Variables)

		if before == nil {
			before = strings.Fields(run.Variables["taito_environments"])
		}
	}

	for _, name := range before {
		if name == project.LocalEnvironment || file.Defines(name) ||
			len(options.environments) > 0 && !slices.Contains(options.environments, name) {
			continue
		}

		migration.MissingEnvironment(&result, name)
	}

	// A check that compared nothing has not found that nothing differs.
	if result.Compared == 0 {
		return fmt.Errorf(
			"the check compared no value of %s with %s, so it cannot tell that they agree",
			target, project.LegacyConfigName,
		)
	}

	result.Sort()
	result.Accept(options.accept)

	if err := writeChecklist(list, migrated.Checklist); err != nil {
		return err
	}

	blocks := checkReport(result, migrated, list, skipped, len(migrated.Edits), app.verbose)

	if err := ui.Write(app.Stdout, blocks...); err != nil {
		return err
	}

	if len(result.Open()) > 0 || len(skipped) > 0 {
		return process.ExitStatus(1)
	}

	return nil
}

func firstLine(text string) string {
	line, _, _ := strings.Cut(text, "\n")
	return line
}

// checkReport describes a check: the differences as a table, the edits
// that are left, and the open items of the checklist.
func checkReport(
	result migration.Result,
	migrated project.Migration,
	list string,
	skipped []string,
	edits int,
	verbose bool,
) []ui.Block {
	open := result.Open()
	header := &ui.Fields{Wrap: true}
	header.Heading("Checked the migration against " + project.LegacyConfigName)
	header.Add("Environments", strings.Join(result.Environments, ", "))
	header.Add("Compared", fmt.Sprintf("%d values", result.Compared))

	switch {
	case len(open) > 0:
		header.Toned(ui.Bad, "Differences", fmt.Sprintf("%d, and %d accepted",
			len(open), len(result.Differences)-len(open)))
	case len(result.Differences) > 0:
		header.Toned(
			ui.Good,
			"Differences",
			fmt.Sprintf("none, and %d accepted", len(result.Differences)),
		)
	default:
		header.Toned(ui.Good, "Differences", "none")
	}

	if len(result.Additions) > 0 {
		header.Add("Additions", fmt.Sprintf(
			"%d settings that %s did not have",
			len(result.Additions), project.LegacyConfigName,
		))
	}

	items := project.OpenItems(migrated.Checklist)
	tone := ui.Good

	if len(items) > 0 {
		tone = ui.Warn
	}

	header.Toned(
		tone,
		"Checklist",
		fmt.Sprintf("%d open of %d: %s", len(items), len(migrated.Checklist), list),
	)

	if edits > 0 {
		header.Toned(ui.Warn, "Edits", fmt.Sprintf(
			"%d lines of project files still have names of the Bash version: run '%s config migrate --write'",
			edits,
			rootName,
		))
	}

	blocks := []ui.Block{header}

	for _, name := range skipped {
		blocks = append(blocks, ui.Text(""), ui.Entries{Tone: ui.Bad, Items: []ui.Entry{{
			Title: "Error: " + project.LegacyConfigName + " does not evaluate for an environment",
			Body:  []ui.Paragraph{{Text: name}},
		}}})
	}

	if shown := result.Differences; len(shown) > 0 {
		if !verbose {
			shown = open
		}

		table := &ui.Table{
			Header: []string{"ENV/AREA/NAME", "TAITO-CONFIG.SH", "TAITO.YAML"},
			Border: true,
		}

		for _, difference := range shown {
			key := difference.Key()

			if difference.Accepted {
				key += " (accepted)"
			}

			table.Row(key, shownValue(difference.Bash, difference.BashSet),
				shownValue(difference.Go, difference.GoSet))
		}

		if len(shown) > 0 {
			blocks = append(blocks, ui.Text(""), ui.Heading("Differences"), table, ui.Paragraph{
				Text: "Fix each in taito.yaml or in the file that reads the value, or accept one that you " +
					"mean with --accept 'ENV/AREA/NAME'; * matches any text, as in --accept '*/compose:*/DEBUG'.",
				Tone: ui.Muted,
			})
		}

		if accept := acceptArguments(open); accept != "" {
			blocks = append(blocks, ui.Paragraph{
				Text: "To accept them all: " + accept,
				Tone: ui.Muted,
			})
		}
	}

	if len(result.Additions) > 0 && verbose {
		table := &ui.Table{Header: []string{"ENV/AREA/NAME", "TAITO.YAML"}, Border: true}

		for _, addition := range result.Additions {
			table.Row(addition.Key(), shownValue(addition.Go, addition.GoSet))
		}

		blocks = append(blocks, ui.Text(""), ui.Heading("Additions"), table, ui.Paragraph{
			Text: "A section of taito.yaml sets these, and " + project.LegacyConfigName +
				" had no such setting. They are not differences and need no --accept.",
			Tone: ui.Muted,
		})
	}

	if len(items) > 0 {
		blocks = append(blocks, ui.Text(""),
			ui.Heading(fmt.Sprintf("Checklist (%d open)", len(items))),
			checklistEntries(items, false))
	}

	status := ui.Status{
		Tone: ui.Good,
		Text: "The migrated project reads what the Bash version read.",
	}

	switch {
	case len(open) > 0:
		status = ui.Status{
			Tone: ui.Bad,
			Text: fmt.Sprintf("%d differences to fix or accept.", len(open)),
		}
	case len(items) > 0:
		status = ui.Status{Tone: ui.Warn, Text: fmt.Sprintf(
			"No differences. %d checklist items are open.", len(items))}
	}

	return append(blocks, ui.Text(""), status)
}

// maxAcceptArguments limits the differences that the report writes
// --accept arguments for.
const maxAcceptArguments = 12

// acceptArguments are the --accept arguments that accept the open
// differences, with * for the environment where every environment has the
// difference under the same name, or nothing when they are too many to
// read.
func acceptArguments(open []migration.Difference) string {
	var keys []string

	for _, difference := range open {
		key := "*/" + difference.Area + "/" + difference.Name

		if !slices.Contains(keys, key) {
			keys = append(keys, key)
		}
	}

	if len(keys) == 0 || len(keys) > maxAcceptArguments {
		return ""
	}

	for index, key := range keys {
		keys[index] = "--accept '" + key + "'"
	}

	return strings.Join(keys, " ")
}

// shownValue is a value in the table of differences.
func shownValue(value string, set bool) string {
	switch {
	case !set:
		return "(not set)"
	case value == "":
		return `""`
	case len(value) > 60:
		return value[:57] + "..."
	}

	return value
}

// checklistEntries lists the items of a checklist, numbered. full adds
// why the migration could not do each and the section of the guide.
func checklistEntries(items []project.ChecklistItem, full bool) ui.Block {
	entries := make([]ui.Entry, 0, len(items))

	for index, item := range items {
		entry := ui.Entry{Title: fmt.Sprintf("%d. %s", index+1, item.Title)}
		shown := item.Uses

		if len(shown) > 6 {
			shown = shown[:6]
		}

		for _, use := range shown {
			text := fmt.Sprintf("%s:%d", use.File, use.Line)

			if use.Text != "" {
				text += "  " + shortText(project.MaskCredentials(use.Text), 100)
			}

			entry.Body = append(entry.Body, ui.Paragraph{Text: text, Tone: ui.Muted})
		}

		if hidden := len(item.Uses) - len(shown); hidden > 0 {
			entry.Body = append(entry.Body, ui.Paragraph{
				Text: fmt.Sprintf("and %d more places, in the checklist file", hidden),
				Tone: ui.Muted,
			})
		}

		if item.Why != "" {
			entry.Body = append(entry.Body, ui.Paragraph{Text: "Why: " + sentence(item.Why)})
		}

		if item.Do != "" {
			entry.Body = append(entry.Body, ui.Paragraph{Text: "Do: " + item.Do})
		}

		if item.Guide != "" && full {
			entry.Body = append(entry.Body, ui.Paragraph{Text: item.Guide, Tone: ui.Muted})
		}

		entries = append(entries, entry)
	}

	return ui.Entries{Tone: ui.Warn, Items: entries}
}

func shortText(text string, limit int) string {
	if len(text) <= limit {
		return text
	}

	return text[:limit-3] + "..."
}

// cleanMigrationReport describes a migration to a taito.yaml without a
// legacy section, in the order that its reader acts on it: a header, the
// problems, the notes to review, where the settings went, the edits of the
// project files, the checklist and the next steps.
func cleanMigrationReport(result migrationResult, tree, verbose bool) []ui.Block {
	migrated := result.migration
	counts := map[string]int{}

	for _, note := range migrated.Notes {
		counts[note.Kind] += max(len(note.Names), 1)
	}

	open := project.OpenItems(migrated.Checklist)
	header := &ui.Fields{Tree: tree, Wrap: true}
	header.Heading("Migrated " + project.LegacyConfigName)
	header.Add("Source", result.source)

	switch {
	case result.written:
		header.Toned(ui.Good, project.ConfigName, result.target)
	case result.kept && result.options.write:
		header.Add(project.ConfigName, result.target+
			" kept as it is; --force writes it again and discards your changes to it")
	case result.kept:
		header.Add(project.ConfigName, result.target+
			" exists; this run changes nothing, and --force prints what the migration would write")
	case !result.options.write:
		header.Add(project.ConfigName, "not written: printed to stdout; pass --write to write it")
	case migrated.Problem != nil:
		header.Toned(
			ui.Bad,
			project.ConfigName,
			"not written: the converted configuration does not load",
		)
	default:
		header.Toned(ui.Warn, project.ConfigName,
			"not written: environments set up by name would stop working")
	}

	header.Add("Environments", strings.Join(migrated.Environments, ", "))

	if len(migrated.Patterns) > 0 {
		header.Add("Patterns", strings.Join(migrated.Patterns, ", "))
	}

	header.Add(
		"Settings",
		fmt.Sprintf("%d kinds mapped to sections, %d left out, %d notes to review",
			counts[project.NoteMapped], counts[project.NoteDropped], counts[project.NoteReview]),
	)

	files := map[string]int{}

	for _, edit := range migrated.Edits {
		files[edit.File]++
	}

	switch {
	case len(migrated.Edits) == 0:
		header.Add("File edits", "none")
	case result.edited:
		header.Toned(
			ui.Good,
			"File edits",
			fmt.Sprintf("%d lines in %d files; review them with git diff",
				len(migrated.Edits), len(files)),
		)
	default:
		header.Add(
			"File edits",
			fmt.Sprintf("%d lines in %d files, with --write", len(migrated.Edits), len(files)),
		)
	}

	tone := ui.Good

	if len(open) > 0 {
		tone = ui.Warn
	}

	where := result.checklist

	if !result.options.write {
		where = "below; --write also writes it to " + result.checklist
	}

	header.Toned(tone, "Checklist", fmt.Sprintf("%d items for you: %s", len(open), where))

	blocks := []ui.Block{header}

	if migrated.Problem != nil {
		blocks = append(blocks, ui.Text(""), ui.Entries{Tone: ui.Bad, Items: []ui.Entry{{
			Title: "Error: the converted configuration does not load",
			Body:  []ui.Paragraph{{Text: migrated.Problem.Error()}},
		}}})
	}

	if len(migrated.Lost) > 0 {
		blocks = append(blocks, ui.Text(""), ui.Entries{Tone: ui.Warn, Items: []ui.Entry{{
			Title: "Warning: environments set up by name would stop working",
			Body: []ui.Paragraph{{Text: strings.Join(migrated.Lost, ", ") +
				" set up environments by name that the migration could not convert to patterns; " +
				"see the review notes."}},
		}}})
	}

	if review := reviewEntries(migrated.Notes, verbose); len(review) > 0 {
		blocks = append(blocks,
			ui.Text(""),
			ui.Heading(fmt.Sprintf("Review (%d)", counts[project.NoteReview])),
			ui.Entries{Tone: ui.Warn, Items: review},
		)
	}

	if fields := noteFields(migrated, project.NoteMapped, verbose); !fields.Empty() {
		blocks = append(blocks, ui.Text(""),
			ui.Heading(fmt.Sprintf("Mapped to sections (%d)", counts[project.NoteMapped])), fields)
	}

	if fields := noteFields(migrated, project.NoteDropped, verbose); !fields.Empty() {
		blocks = append(blocks, ui.Text(""),
			ui.Heading(fmt.Sprintf("Left out (%d)", counts[project.NoteDropped])), fields)
	}

	if counts[project.NoteDropped] > 0 && !verbose {
		blocks = append(blocks, ui.Paragraph{Text: "--verbose names them.", Tone: ui.Muted})
	}

	if len(migrated.Edits) > 0 {
		title := "File edits that --write makes"

		if result.edited {
			title = "File edits made"
		}

		blocks = append(
			blocks,
			ui.Text(""),
			ui.Heading(fmt.Sprintf("%s (%d)", title, len(migrated.Edits))),
		)

		if result.edited && !verbose {
			table := &ui.Table{Indent: "  "}

			for _, file := range slices.Sorted(maps.Keys(files)) {
				table.Row(file, fmt.Sprintf("%d lines", files[file]))
			}

			blocks = append(blocks, table, ui.Paragraph{
				Text: "git diff shows each line; --verbose lists them here.", Tone: ui.Muted,
			})
		} else {
			lines := make([]string, 0, 3*len(migrated.Edits))

			for _, edit := range migrated.Edits {
				lines = append(lines, fmt.Sprintf("%s:%d", edit.File, edit.Line))

				if edit.Old != "" {
					lines = append(
						lines,
						"  - "+project.MaskCredentials(strings.TrimSpace(edit.Old)),
					)
				}

				lines = append(lines, "  + "+project.MaskCredentials(strings.TrimSpace(edit.New)))
			}

			blocks = append(blocks, ui.Text(strings.Join(lines, "\n")))
		}
	}

	if len(open) > 0 {
		blocks = append(blocks, ui.Text(""),
			ui.Heading(fmt.Sprintf("Checklist (%d)", len(open))),
			checklistEntries(open, true))
	}

	return append(blocks, ui.Text(""), ui.Heading("Next steps"), cleanMigrationSteps(result))
}

// cleanMigrationSteps are the next steps after a migration.
func cleanMigrationSteps(result migrationResult) ui.Block {
	migrated := result.migration
	check := rootName + " config migrate --check"

	switch {
	case migrated.Problem != nil:
		return ui.Numbered(
			"Fix what the error above names, in "+project.LegacyConfigName+".",
			"Read the guide: "+project.MigrationGuide+"#troubleshooting",
		)
	case result.lost:
		return ui.Numbered(
			"Write the patterns by hand, or write "+project.ConfigName+" anyway: "+
				migrateCommandLine(result.options, "--accept-lost-environments"),
			"Read the guide: "+project.MigrationGuide+"#environments-set-up-by-name",
		)
	case result.options.write:
		return ui.Numbered(
			"Review the changes: git status, git diff",
			"Check the configuration: "+rootName+" config validate",
			"Compare with the Bash version: "+check,
			"Commit, then work through the checklist and run the check again until both are empty.",
			"Follow the guide from step 4: "+project.MigrationGuide+"#4-check-the-result",
		)
	}

	return ui.Numbered(
		"Read this report: it changes nothing yet.",
		"Commit your work, then write the migration: "+migrateCommandLine(result.options),
		"Follow the guide: "+project.MigrationGuide,
	)
}
