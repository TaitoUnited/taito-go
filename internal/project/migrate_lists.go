package project

import (
	"slices"
	"strings"
	"unicode"
)

// wordList describes a setting of taito-config.sh that holds a list of
// words, which every reader splits at whitespace.
type wordList struct {
	// blank tells that a reader tests whether the value is empty, so that a
	// value of only whitespace differs from an empty one.
	blank bool
	// target tells that the list names targets of a type, which
	// taito::is_target_of_type, exported to the handlers of Bash extensions,
	// finds by matching " WORD " in " VALUE ": a word next to a line break
	// or a tab does not match.
	target bool
	// aliases are the settings that the runtime copies the value to as is,
	// such as taito_container_targets, which a project file may read.
	aliases []string
}

// wordLists are the settings whose line breaks, indentation and spacing
// mean nothing to their readers: the legacy runtime splits them into words
// (for x in ${name}, or echo | tr | sort | xargs), and the Go handlers,
// the migration and the loader with strings.Fields. The migration writes
// them tidily; see tidyList.
//
// Left out, and written as taito-config.sh sets them, are the settings
// whose layout matters: link_urls and taito_secret_hints are read a line
// at a time and their entries contain spaces, and taito_storages is
// compared as a whole with one of its words by the autocomplete and
// descriptions plugins. taito_plugins becomes legacy.plugins, and the
// migration writes taito_environments itself.
var wordLists = map[string]wordList{
	// The runtime appends taito_local_secrets or taito_remote_secrets to
	// taito_secrets (src/config.bash) and the secret commands split it
	// (parseSecretSpecs), but the secret and generate-secrets handlers skip
	// an empty taito_secrets.
	"taito_secrets":        {blank: true},
	"taito_local_secrets":  {},
	"taito_remote_secrets": {},
	// exportCISecrets splits them.
	"taito_cicd_secrets":    {},
	"taito_testing_secrets": {},
	// The targets: src/core.bash derives taito_targets from the others when
	// it is empty, and Terraform gets taito_containers and taito_functions
	// also as taito_container_targets and taito_function_targets.
	"taito_targets":         {blank: true, target: true},
	"taito_containers":      {target: true, aliases: []string{"taito_container_targets"}},
	"taito_functions":       {target: true, aliases: []string{"taito_function_targets"}},
	"taito_static_contents": {target: true},
	"taito_databases":       {target: true},
	"taito_buckets":         {target: true},
	// The host container of the runtime and the extension loader split
	// them.
	"taito_networks":   {},
	"taito_mounts":     {},
	"taito_extensions": {},
}

// tidyList returns the value of a word list without the line breaks and
// indentation of taito-config.sh: one word on its own, the words a line
// when the value had line breaks, and otherwise the words separated by
// spaces. A list of words a line ends in a line break, as the values of
// taito-config.sh do, so that its last word is not followed by a space when
// taito::is_target_of_type pads the value. The words and their order stay,
// so that every reader splits the same words.
//
// The value stays as it is when the setting is not a word list, when a
// project file other than the sourced configuration reads it, when it has
// whitespace that Bash does not split at, when it is only whitespace and a
// reader tells that from empty, and when the layout would change which
// words taito::is_target_of_type matches in a list of targets.
func (m *migrator) tidyList(name, value string) string {
	list, found := wordLists[name]

	if !found || m.projectReads(name, list.aliases) ||
		strings.ContainsFunc(value, func(r rune) bool {
			return unicode.IsSpace(r) && !strings.ContainsRune(" \t\n", r)
		}) {
		return value
	}

	words := strings.Fields(value)
	lines := strings.Join(words, "\n") + "\n"
	spaced := strings.Join(words, " ")

	switch {
	case len(words) == 0 && list.blank:
		return value
	case len(words) == 0:
		return ""
	case list.target:
		// A word on its own and words separated by spaces all match, and no
		// word of a list a line does.
		switch matched := matchedTargets(value, words); {
		case matched == len(words):
			return spaced
		case matched == 0:
			return lines
		default:
			return value
		}
	case len(words) == 1:
		return words[0]
	case strings.Contains(value, "\n"):
		return lines
	default:
		return spaced
	}
}

// matchedTargets counts the words that taito::is_target_of_type finds in
// a list of targets.
func matchedTargets(value string, words []string) int {
	count := 0

	for _, word := range words {
		if strings.Contains(" "+value+" ", " "+word+" ") {
			count++
		}
	}

	return count
}

// tidied tells whether the migration writes the setting with tidyList, so
// that the setting that taito.yaml exports splits into the same words as
// that of taito-config.sh, but need not be the same text.
func (m *migrator) tidied(name string) bool {
	list, found := wordLists[name]
	return found && !m.projectReads(name, list.aliases)
}

// projectReads tells whether a project file other than the sourced
// configuration refers to the setting or one of its aliases.
func (m *migrator) projectReads(name string, aliases []string) bool {
	if m.references == nil {
		return false
	}

	return m.references.has(name) || slices.ContainsFunc(aliases, m.references.has)
}
