package project

import (
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/cliname"
)

// The Bash version answered its own confirmations in CI/CD, where its
// images set taito_mode=ci. The Go version asks before a change that
// removes or replaces something, and without a terminal it needs --yes.
// The migration adds --yes to such a command where it runs in CI/CD, and
// lists the others, which may run without a terminal.

// askingCommands are the commands, by the key of their words, that ask
// for confirmation in the Go version before they change something, and
// whether they ask in local, the environment of a command without one.
// A teardown asks always; a database change in a remote environment.
var askingCommands = map[string]bool{
	"down":    false, // environment down of a remote environment
	"stop":    false, // the same, in a remote environment
	"db-drop": true, "db-create": true, "db-recreate": true, "db-users": true,
	"db-import": false, "db-restore": false,
	"env-destroy": true, "environment-destroy": true, "environment-down": true,
	"secret-rotate": true, "secret-update": true,
}

// ciCommands are the commands, by the key of their words, that the Bash
// version ran without a question in CI/CD, and that the Go version asks
// about there unless they have --yes: Terraform asks before it applies a
// change, and a workflow with a teardown step asks too.
var ciCommands = []string{
	"env-apply", "env-init", "environment-apply", "environment-init",
	"deploy", "deployment-deploy",
}

// asks tells whether a call of the Bash version, after the migration,
// asks for confirmation, and inCI whether it does so in CI/CD only.
func (m *migrator) asks(c call) (asks, inCI bool) {
	if c.task != "" || len(c.words) == 0 {
		return false, false
	}

	key := strings.Join(c.words, "-")

	if slices.Contains(ciCommands, key) {
		return true, true
	}

	inLocal, found := askingCommands[key]

	if !found {
		return false, false
	}

	return inLocal || m.remoteAddress(c.address), false
}

// remoteAddress tells whether the address of a call names an environment
// other than local: one of the project, a name that one of its patterns
// matches, or a variable, as in pr-${PR_NUMBER}. Another name is a target.
func (m *migrator) remoteAddress(address string) bool {
	for part := range strings.SplitSeq(address, ":") {
		part = strings.Trim(part, `"'\`)
		_, environment := m.full[part]

		switch {
		case part == "" || part == LocalEnvironment:
		case environment, strings.Contains(part, "$"), slices.Contains(m.listed, part):
			return true
		case slices.ContainsFunc(m.logic.samples, func(sample environmentSample) bool {
			matched, _ := path.Match(sample.pattern, part)
			return matched
		}):
			return true
		}
	}

	return false
}

// localDown tells whether a call is the down of the containers of local,
// which the Bash version ran as docker compose down -v.
func (m *migrator) localDown(c call) bool {
	return c.task == "" && slices.Equal(c.words, []string{"down"}) && !m.remoteAddress(c.address)
}

// commandEnd is where the command that a call starts ends on the line: at
// an operator of the shell, or at the end of a string of YAML or JSON.
var commandEnd = regexp.MustCompile(`&&|\|\||[;|)]|"\s*,?\s*$|"\s*:`)

// hasOption tells whether the command that starts at index of line has one
// of the options.
func hasOption(line string, index int, options ...string) bool {
	rest := line[index:]

	if end := commandEnd.FindStringIndex(rest); end != nil {
		rest = rest[:end[0]]
	}

	return slices.ContainsFunc(strings.Fields(rest), func(field string) bool {
		return slices.Contains(options, strings.Trim(field, `"'\`))
	})
}

// ciMode tells whether a line of a file runs in CI/CD as the Bash version
// knew it: a workflow, a line that sets taito_mode=ci, or a shell script
// that sets it for its commands.
func (m *migrator) ciMode(file, line string) bool {
	scanned := m.usage.files[file]

	switch {
	case scanned == nil:
		return false
	case scanned.kind == kindWorkflow, strings.Contains(line, "taito_mode=ci"):
		return true
	case scanned.kind == kindShell:
		return ciModeScript.MatchString(m.usage.text(file))
	}

	return false
}

// ciModeScript is a shell script that sets taito_mode=ci for the commands
// that it runs, as a script of CI/CD did for the Bash version.
var ciModeScript = regexp.MustCompile(`(?m)^\s*(?:export\s+)?taito_mode=["']?ci\b`)

// confirmed returns the rewritten command of a call with the options that
// keep it working as the Bash version did: --volumes for a down of local,
// which removed the volumes, and --yes for a command that asks for
// confirmation where the line runs in CI/CD. The options go right after
// the command words, where an alias passes them before the target.
func (m *migrator) confirmed(file, line string, c call) string {
	text := c.text

	if m.localDown(c) && !hasOption(line, c.end, "--volumes") {
		text += " --volumes"
	}

	if asks, _ := m.asks(c); asks && !hasOption(line, c.end, "--yes") && m.ciMode(file, line) {
		text += " --yes"
	}

	return text
}

// checkConfirmations puts on the checklist the commands of the Go version
// on a line, as the migration leaves it, that ask for confirmation and
// have no --yes: outside CI/CD they may run without a terminal, and in
// CI/CD a person wrote them so.
func (m *migrator) checkConfirmations(file string, number int, line string) {
	ci := m.ciMode(file, line)

	for _, match := range goCall.FindAllStringSubmatchIndex(line, -1) {
		c := m.callOf(line, match[2], len(cliname.Command))

		if c.problem != "" || c.text == "" || hasOption(line, c.end, "--yes") {
			continue
		}

		if asks, inCI := m.asks(c); !asks || inCI && !ci {
			continue
		}

		command := cliname.Command + " " + strings.Join(c.words, " ")
		m.checklist.add(ChecklistItem{
			ID:    "confirm:" + file,
			Kind:  ItemDecide,
			Title: "Check the commands in " + file + " that ask for confirmation",
			Uses:  []Use{{File: file, Line: number, Text: strings.TrimSpace(line)}},
			Why: "the Bash version answered its own questions in CI/CD, and the Go version asks " +
				"before a command such as '" + command + "' changes something; without a terminal it " +
				"fails unless the command has --yes. The migration adds --yes where the file is a " +
				"CI/CD workflow or sets taito_mode=ci, and cannot tell whether these lines run " +
				"without a terminal",
			Do: "Run each command with --plan right after " + cliname.Command + " to see what it " +
				"changes. Where it runs without a terminal, as in CI/CD or from another program, add " +
				"--yes right after the command words, such as '" + cliname.Command +
				" db drop:pr-1 --yes'. Then mark this as done.",
			Guide: guideConfirm,
		})
	}
}
