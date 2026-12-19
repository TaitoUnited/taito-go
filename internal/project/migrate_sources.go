package project

import (
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/cliname"
)

// sourceCall is the taito command in source code or another file that the
// migration does not edit: the word taito before a command word, not part
// of a longer name such as taito-go, @taito/ or taito.yaml.
var sourceCall = regexp.MustCompile(`(?:^|[^A-Za-z0-9_./@-])(taito)\s+[a-z]`)

// checkSourceCalls puts on the checklist the files that the migration does
// not edit, such as source code, that run the taito command of the Bash
// version or show it in a help text. A word taito in a sentence is not one:
// the word after it must be a command or an alias with an address.
func (m *migrator) checkSourceCalls() {
	var uses []Use

	for _, file := range m.usage.paths(kindOther) {
		if slices.Contains(otherCI, file) {
			continue
		}

		scanned := m.usage.files[file]

		for index, line := range scanned.lines {
			if scanned.comment[index] || !m.runsTaito(line) {
				continue
			}

			uses = append(uses, Use{File: file, Line: index + 1, Text: strings.TrimSpace(line)})
		}
	}

	if len(uses) == 0 {
		return
	}

	m.checklist.add(ChecklistItem{
		ID:    "source-calls",
		Kind:  ItemEdit,
		Title: "Change the source files that run the taito command of the Bash version",
		Uses:  uses,
		Why: "the migration edits shell scripts, package.json and GitHub workflows, but not " +
			"source code or other files, which run taito or name it in a help text all the same",
		Do: "Replace taito with " + cliname.Command + " and check each command against the " +
			"command mapping of the guide, with --plan right after " + cliname.Command + ". A " +
			"command that asks for confirmation needs --yes where it runs without a terminal. " +
			"The item goes when no listed file runs taito.",
		Guide: guideRuns,
	})
}

// runsTaito tells whether a line runs the taito command: taito before a
// command or a task that the migration knows, or before an alias with an
// address, as in taito release:prod.
func (m *migrator) runsTaito(line string) bool {
	for _, match := range sourceCall.FindAllStringSubmatchIndex(line, -1) {
		c := m.call(line, match[2])

		switch {
		case len(c.words) == 0:
		case c.address != "" || aliasAddress.MatchString(line[match[2]:]):
			return true
		case c.text != "",
			c.problem != "" && !strings.HasPrefix(c.problem, "the Go version has no command"):
			return true
		}
	}

	return false
}

// aliasAddress is taito before the words of an alias with an address, as
// in taito release:prod or taito db connect:dev.
var aliasAddress = regexp.MustCompile(
	`^taito\s+(?:[a-z][a-z0-9-]*\s+){0,2}[a-z][a-z0-9-]*:[A-Za-z0-9$]`,
)

// bashReference is a line that names a file of the configuration of the
// Bash version, which step 7 of the guide deletes.
var bashReference = regexp.MustCompile(`(?:^|[^A-Za-z0-9_-])(?:taito-config\.sh|scripts/taito/)`)

// bashEnvironmentSetting is a line of documentation that explains the
// environment settings of the Bash version.
var bashEnvironmentSetting = regexp.MustCompile(`\btaito_(?:target_)?env\b`)

// checkBashReferences puts on the checklist the lines of the project that
// name the configuration files of the Bash version, which go at the end of
// the migration, and the documentation that explains taito_env and
// taito_target_env, which the Go version replaces with TAITO_ENV.
func (m *migrator) checkBashReferences() {
	var uses []Use

	for _, file := range slices.Sorted(maps.Keys(m.usage.files)) {
		scanned := m.usage.files[file]

		// A changelog tells the history, which stays as it was.
		name := strings.ToUpper(path.Base(file))

		if strings.HasPrefix(name, "CHANGELOG") || strings.HasPrefix(name, "CHANGES") {
			continue
		}

		for index, line := range scanned.lines {
			if bashReference.MatchString(line) ||
				scanned.kind == kindProse && bashEnvironmentSetting.MatchString(line) {
				uses = append(uses, Use{File: file, Line: index + 1, Text: strings.TrimSpace(line)})
			}
		}
	}

	if len(uses) == 0 {
		return
	}

	m.checklist.add(ChecklistItem{
		ID:    "bash-references",
		Kind:  ItemDecide,
		Title: "Update the lines that name the configuration of the Bash version",
		Uses:  uses,
		Why: "step 7 of the guide deletes taito-config.sh and scripts/taito, and the Go version has " +
			"no taito_env or taito_target_env: a command reads TAITO_ENV, and a setting is under " +
			"variables or a section of taito.yaml",
		Do: "Point each line at taito.yaml, or explain TAITO_ENV and the variables of taito.yaml " +
			"instead, or remove the line. Mark this as done when the lines are right.",
		Guide: guideDelete,
	})
}
