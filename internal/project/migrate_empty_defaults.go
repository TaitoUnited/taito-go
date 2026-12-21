package project

import (
	"maps"
	"regexp"
	"slices"
	"strings"
)

// emptyDefaults decides the settings that become variables with an empty
// value in the environments that do not set them: a project file reads
// the setting, and some environments set it and others not. The Bash
// version rendered such a setting as empty where it was not set, while
// Taito refuses to render a file that reads a variable that it does not
// have. A setting that a file reads in a form that tells unset from empty,
// such as ${NAME-default}, ${NAME?error} or ${NAME+other}, stays unset, so
// that the file keeps its behaviour; ${NAME}, ${NAME:-default},
// ${NAME:?error} and ${NAME:+other} read both alike.
func (m *migrator) emptyDefaults() map[string]bool {
	defaults := map[string]bool{}

	for setting := range m.needed {
		set, unset := false, false

		for _, full := range m.full {
			if _, found := full[setting]; found {
				set = true
			} else {
				unset = true
			}
		}

		if set && unset && !m.tellsUnset(setting) {
			defaults[setting] = true
		}
	}

	if len(defaults) > 0 {
		names := make([]string, 0, len(defaults))

		for _, setting := range slices.Sorted(maps.Keys(defaults)) {
			names = append(names, m.needed[setting])
		}

		m.noteWith(
			noteDetail{summary: "empty in the environments that do not set them: " + joinAnd(names),
				guide: guideVariables},
			NoteMapped,
			"variables",
			"empty in the environments that do not set them: "+joinAnd(names)+
				". Project files read them, and the Bash version gave a file an empty value where "+
				"taito-config.sh did not set one, while Taito does not render a file that reads a "+
				"variable that it does not have",
			"",
		)
	}

	return defaults
}

// unsetOperator matches the ${NAME-…}, ${NAME?…} and ${NAME+…} forms of
// a reference, which tell an unset variable from an empty one.
var unsetOperator = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)[-?+]`)

// tellsUnset tells whether a project file reads the setting, under its
// old or its new name, in a form that tells unset from empty.
func (m *migrator) tellsUnset(setting string) bool {
	names := []string{setting, m.names.renamed(setting), m.needed[setting]}

	for _, name := range names {
		for _, use := range slices.Concat(m.usage.refers(name), m.usage.reads(name)) {
			for _, match := range unsetOperator.FindAllStringSubmatch(use.Text, -1) {
				if slices.Contains(names, match[1]) {
					return true
				}
			}
		}
	}

	return false
}

// UnsetSettingsItem is the checklist item of the settings that a rendered
// file reads and that taito-config.sh sets in no environment.
const UnsetSettingsItem = "unset-settings"

// strictReference is a ${NAME} reference, the only form that Taito
// replaces in a rendered file, and the one that fails when Taito has no
// variable NAME. The first group is the $ of an escaped $${.
var strictReference = regexp.MustCompile(`(\$?)\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// shellName is a name in capitals, such as HOME or BUILD_ID, which the
// shell or the CI system sets rather than taito-config.sh.
var shellName = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)

// renderedFiles collects the files that the deployments of an
// environment render, as paths relative to the project.
func (m *migrator) renderedFiles(environment string, document map[string]any) {
	deployments, _ := document["deployments"].(map[string]any)

	for _, kind := range []string{"helm", "terraform"} {
		entries, _ := deployments[kind].(map[string]any)

		for _, entry := range entries {
			settings, _ := entry.(map[string]any)
			render, _ := settings["render"].(map[string]any)
			files, _ := render["files"].([]any)

			for _, file := range files {
				if name, ok := file.(string); ok {
					path := m.settingsFile(name, environment)
					m.rendered[path] = true
					m.renderedKinds[path] = kind
				}
			}
		}
	}
}

// unsetSettings puts on the checklist the settings that a rendered file
// reads as ${NAME} and that no environment of taito-config.sh sets. The
// Bash version replaced them with envsubst, which gives an unset name the
// value of the shell or nothing; Taito stops with an error, so a person
// decides: most are leftovers or typos. Left out are the settings that
// taito-config.sh sets, those that Taito provides or the migration
// renames, those that the Bash version set while a command ran, which
// have items of their own, and $${ literals. Names in capitals are listed
// apart, as the shell or the CI system likely set them.
func (m *migrator) unsetSettings() {
	if m.usage == nil {
		return
	}

	var (
		uses         []Use
		names, shell []string
		seenUse      = map[Use]bool{}
	)

	for _, file := range slices.Sorted(maps.Keys(m.rendered)) {
		scanned := m.usage.files[file]

		if scanned == nil {
			continue
		}

		for index, line := range scanned.lines {
			if scanned.comment[index] {
				continue
			}

			for _, match := range strictReference.FindAllStringSubmatch(line, -1) {
				name := match[2]

				if match[1] != "" || m.raw[name] || provided(name) || m.names.from[name] != "" ||
					m.names.to[name] != "" || m.names.problems[name] != "" ||
					commandState[name] != "" ||
					strings.HasPrefix(name, "taito_") && !LegacyVariable(name) {
					continue
				}

				use := Use{File: file, Line: index + 1, Text: strings.TrimSpace(line)}

				if !seenUse[use] {
					seenUse[use] = true
					uses = append(uses, use)
				}

				switch {
				case shellName.MatchString(name):
					if !slices.Contains(shell, name) {
						shell = append(shell, name)
					}
				case !slices.Contains(names, name):
					names = append(names, name)
				}
			}
		}
	}

	if len(uses) == 0 {
		return
	}

	slices.Sort(names)
	slices.Sort(shell)

	why := "the Bash version rendered these files with envsubst, which gives a name that nothing " +
		"sets an empty value; the Go version stops with the error that the file refers to a name " +
		"that is neither under variables in taito.yaml nor a TAITO_* value. "

	if len(names) > 0 {
		why += "taito-config.sh sets " + joinAnd(names) + " in no environment, so the lines are " +
			"most likely leftovers or typos"
	}

	if len(shell) > 0 {
		if len(names) > 0 {
			why += "; "
		}

		looks := " look like variables of the shell or the CI system, which envsubst read"

		if len(shell) == 1 {
			looks = " looks like a variable of the shell or the CI system, which envsubst read"
		}

		why += joinAnd(shell) + looks + " from its environment and Taito does not"
	}

	do := "For each line, remove the reference if nothing needs it, or define the name under " +
		"variables in taito.yaml, as NAME: \"\" where an empty value is what is meant. The " +
		"item goes when every name is under variables."

	// taito.yaml refuses a variable whose name starts with taito_.
	for _, name := range names {
		if variable, reserved := strings.CutPrefix(name, "taito_"); reserved && variable != "" {
			do = "For each line, remove the reference if nothing needs it, or define the name " +
				"under variables in taito.yaml, as NAME: \"\" where an empty value is what is " +
				"meant. taito.yaml refuses a variable whose name starts with taito_, so rename " +
				"such a reference in the file first, such as ${" + name + "} to ${" + variable +
				"}, and define the new name. The item goes when no file reads a name that is not " +
				"under variables."

			break
		}
	}

	m.checklist.add(ChecklistItem{
		ID:       UnsetSettingsItem,
		Kind:     ItemDecide,
		Title:    "Remove or define the settings that rendered files read and nothing sets",
		Uses:     uses,
		Settings: slices.Concat(names, shell),
		Why:      why,
		Do:       do,
		Guide:    guideVariables,
	})

	m.noteWith(
		noteDetail{
			summary: "rendered files read " + joinAnd(slices.Concat(names, shell)) +
				", which nothing sets: see the checklist",
			guide: guideVariables,
		},
		NoteReview,
		"variables",
		"rendered files read "+joinAnd(
			slices.Concat(names, shell),
		)+", which taito-config.sh sets in "+
			"no environment: the Bash version rendered them empty, and Taito stops with an error; "+
			"the checklist item "+UnsetSettingsItem+" lists the lines",
		"",
	)
}
