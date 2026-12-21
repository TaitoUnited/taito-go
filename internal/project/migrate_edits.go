package project

import (
	"cmp"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/cliname"
	"github.com/TaitoUnited/taito-go/internal/fsutil"
	"github.com/TaitoUnited/taito-go/internal/shortform"
)

// FileEdit is a mechanical edit of one line of a project file that the
// migration makes with --write.
type FileEdit struct {
	// File is the file, as a slash-separated path relative to the project.
	File string
	// Line is the number of the line, from 1. A line after the last one
	// of the file is added to it.
	Line int
	// Old and New are the line before and after, without the line break.
	// New may hold line breaks, to add lines before the end of the edit.
	Old, New string
	// Delete removes the line, line break included, in place of New.
	Delete bool
}

// renamesReferences tells whether the migration renames the ${name}
// references of a file of the kind. A workflow of GitHub Actions is not
// one: its steps do not run under Taito, so a setting that one reads is a
// variable that the workflow sets itself.
func (kind fileKind) renamesReferences() bool {
	return kind == kindCompose || kind == kindValues || kind == kindShell || kind == kindPackage
}

// shellToken is a word of a shell command, quotes and the expressions of
// GitHub Actions, such as ${{ github.event.number }}, included.
var shellToken = regexp.MustCompile(
	`^(?:\\"[^"]*\\"|"[^"]*"|'[^']*'|\$\{\{[^}]*\}\}|[^\s;&|()"'\\])+`,
)

// unquote returns a token without the quotes around it.
func unquote(text string) string {
	for _, quote := range []string{`\"`, `"`, `'`} {
		if len(text) >= 2*len(quote) && strings.HasPrefix(text, quote) &&
			strings.HasSuffix(text, quote) {
			return text[len(quote) : len(text)-len(quote)]
		}
	}

	return text
}

// bashOptions are the options of the Bash version that go: -z ran the
// built-in command instead of a script of package.json, and
// taito_options repeated the options of the calling command.
var bashOptions = []string{
	"-z",
	"--skip-override",
	"${taito_options}",
	"$taito_options",
	"-q",
	"--quiet",
	"-c",
	"--continue",
	"-d",
	"--dev",
	"-r",
	"--root",
	"--amd64",
	"--arm64",
	"--debug",
}

// keptOptions are the options of the Bash launcher that the Go version
// has under the same name.
var keptOptions = []string{"-v", "--verbose"}

// changedCommands are commands of the Bash version that the Go version
// has under the same name but with another meaning, or not at all, with
// what to do instead.
var changedCommands = map[string]string{
	"init": "the init of the Bash version prepared the databases of the environment: with the " +
		"docker-compose plugin it created them, with the sqitch-db plugin it deployed the " +
		"migrations, and --clean recreated them first. Run those commands instead, such as '" +
		cliname.Command + " db recreate' and '" + cliname.Command + " db deploy'",
	"clean": "the clean of the Bash version removed the containers, the images and the " +
		"node_modules directories; run '" + cliname.Command + " down' and remove the rest in the script",
	"upgrade":     "the Go version is upgraded by its installer and by the GitHub Action",
	"conventions": "the Go version does not check Git conventions",
	"env-merge":   "merge the branches with git",
	"ci":          "the CI workflow decides what runs; call the commands of the steps directly",
	"artifact": "build images with '" + cliname.Command + " image bake --image-tag TAG TARGET', " +
		"whose Bake file pushes them, and promote them with '" + cliname.Command + " image promote'",
	"build": "build images with '" + cliname.Command + " image bake'",
	"build-release": "the build release of the Bash version ran the semantic-release plugin: the npm " +
		"script release-post:ENV, with a token of the version control exported. The Go version has no " +
		"command for it: run semantic-release, or the script, as a step of the workflow, with the " +
		"token that the step needs, as " + guideVersioning + " shows",
	"test-env":  "run the test task of the target, such as '" + cliname.Command + " test:server:dev'",
	"hours":     "the Go version has no hour reporting",
	"issue":     "the Go version has no issue commands",
	"feat":      "the Go version has no Git branch commands",
	"workspace": "the Go version has no workspace commands",
	"docs":      "write a task named docs",
	"dash":      "the Go version has no dashboard command",
}

// call is a taito command of the Bash version on a line.
type call struct {
	// start and end are the range of the command on the line, from the
	// taito word to the end of its last argument that the migration read.
	start, end int
	// text is the command after the migration, or "" when it cannot be
	// rewritten, and problem tells why.
	text, problem string
	// words are the command words, such as db import, and task the task
	// that the command runs, if it runs one.
	words []string
	task  string
	// address is the address of the last command word, such as
	// server:dev, when the command is rewritten with it.
	address string
}

// calls finds the taito commands of the Bash version on a line and what
// each becomes. known tells whether the Go version has a command or a
// short form for words with an address target, or a task.
func (m *migrator) calls(line string) []call {
	var found []call

	for _, match := range bashCall.FindAllStringSubmatchIndex(line, -1) {
		found = append(found, m.call(line, match[2]))
	}

	return found
}

// call reads the taito command that starts at index of line.
func (m *migrator) call(line string, index int) call {
	return m.callOf(line, index, len("taito"))
}

// callOf reads the command whose name of length characters starts at
// index of line: taito, or taito-go after the migration.
func (m *migrator) callOf(line string, index, length int) call {
	position := index + length

	var tokens []string

	var ends []int

	for {
		rest := strings.TrimLeft(line[position:], " \t")
		position = len(line) - len(rest)
		text := shellToken.FindString(rest)

		if text == "" {
			break
		}

		position += len(text)
		tokens = append(tokens, text)
		ends = append(ends, position)
	}

	result := call{start: index, end: index + length}
	kept := []string{cliname.Command}
	next := 0

	builtin, unknown := false, ""

	// The options before the command.
	for next < len(tokens) {
		text := unquote(tokens[next])

		switch {
		case slices.Contains(bashOptions, text):
			builtin = builtin || text == "-z" || text == "--skip-override"
		case slices.Contains(keptOptions, text):
			kept = append(kept, tokens[next])
		case strings.HasPrefix(text, "-"):
			unknown = text
		}

		if !strings.HasPrefix(text, "-") && !slices.Contains(bashOptions, text) {
			break
		}

		result.end = ends[next]
		next++
	}

	if unknown != "" {
		result.problem = "the Go version does not have the option " + unknown + " of the Bash launcher"
		return result
	}

	// The command words: at most three, of which the last may have an
	// address.
	var words []string

	address, last := "", next

	for last < len(tokens) && len(words) < 3 {
		word, rest, found := strings.Cut(unquote(tokens[last]), ":")

		if !commandWord.MatchString(word) {
			break
		}

		words = append(words, word)
		last++

		if found {
			address = rest
			break
		}
	}

	if len(words) == 0 {
		result.problem = "the migration cannot read the command"
		return result
	}

	// The longest words that name a command.
	for count := len(words); count > 0; count-- {
		used := ""

		if count == len(words) {
			used = address
		}

		replaced, task, problem, known := m.bashCommand(words[:count], used, builtin)

		if !known {
			continue
		}

		result.words, result.task = words[:count], task

		if count == len(words) {
			result.address = address
		}

		if problem != "" {
			result.problem = problem
			return result
		}

		tail := slices.Clone(replaced)

		switch {
		case slices.Equal(replaced, words[:count]):
			// The words stay as they are written, quotes included.
			tail = slices.Clone(tokens[next : next+count])
		case count == len(words) && address != "":
			tail[len(tail)-1] += ":" + address
			quoted := tokens[next+count-1]

			if quote := quoteOf(quoted); quote != "" {
				tail[len(tail)-1] = quote + tail[len(tail)-1] + quote
			}
		}

		result.end = ends[next+count-1]
		result.text = strings.Join(append(kept, tail...), " ")

		if key := shortform.Key(words[:count]); key == "deploy" || key == "deployment-deploy" {
			labels, end, problem := deployLabels(tokens[next+count:], ends[next+count:])

			switch {
			case problem != "":
				result.text, result.problem = "", problem
			case end > 0:
				result.text += " " + labels
				result.end = end
			}
		}

		return result
	}

	result.words = words
	result.problem = "the Go version has no command or task named " + strings.Join(words, " ")

	return result
}

var commandWord = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// deployLabel is a label of deployment deploy:ENV TAG LABEL in the Bash
// version, written as it is.
var deployLabel = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)

// deployLabels converts the labels that follow the tag of deployment
// deploy:ENV TAG LABEL ... of the Bash version, whose helm plugin added the
// values file scripts/helm-LABEL.yaml for each, to --render options. args
// are the tokens after the command words and ends their ends on the line.
// It returns the tag and the options, and the end of the last label, or
// a problem when a label is not written as it is; end is 0 without
// labels.
func deployLabels(args []string, ends []int) (text string, end int, problem string) {
	if len(args) < 2 || slices.ContainsFunc(args, func(arg string) bool {
		return strings.HasPrefix(unquote(arg), "-")
	}) {
		return "", 0, ""
	}

	words := []string{args[0]}

	for _, label := range args[1:] {
		if !deployLabel.MatchString(label) {
			return "", 0, "the helm plugin of the Bash version added scripts/helm-LABEL.yaml for each " +
				"label after the tag, and the migration cannot read " + label + " as one; pass each " +
				"file with --render, such as '" + cliname.Command +
				" deploy:ENV TAG --render scripts/helm-LABEL.yaml'"
		}

		words = append(words, "--render", "scripts/helm-"+label+".yaml")
	}

	return strings.Join(words, " "), ends[len(ends)-1], ""
}

// quoteOf returns the quote around a token, or "".
func quoteOf(text string) string {
	for _, quote := range []string{`\"`, `"`, `'`} {
		if strings.HasPrefix(text, quote) && strings.HasSuffix(text, quote) &&
			len(text) >= 2*len(quote) {
			return quote
		}
	}

	return ""
}

// bashCommand tells what the words of a command of the Bash version
// become: the words of the Go command, the task that they run if they run
// one, a problem when the command changed, and whether the words name a
// command at all. address is the address of the last word, and builtin
// tells that the call had -z, which ran the command of the Bash version
// itself instead of the script of package.json that replaced it.
func (m *migrator) bashCommand(
	words []string,
	address string,
	builtin bool,
) (replaced []string, task, problem string, known bool) {
	key := shortform.Key(words)
	target, _, _ := strings.Cut(address, ":")
	form, short := shortform.Find(key)

	// util test ran the test suites of a target, which the task
	// test-TARGET does.
	if key == "util-test" || key == "test" {
		switch {
		case target != "" && m.tasks["test-"+target]:
			return []string{"test"}, "test-" + target, "", true
		case m.tasks["test"]:
			return []string{"test"}, "test", "", true
		}

		return nil, "", "the Bash version ran the test suites of " + cmp.Or(target, "the targets") +
			" here, and the project has no test-suites file from which the migration could " +
			"write a task for them", true
	}

	switch name := key; {
	case builtin:
	case target != "" && m.tasks[key+"-"+target]:
		return words, key + "-" + target, "", true
	case m.tasks[name] && short && m.shadowed(name):
		return nil, "", "in the Bash version the package.json script " + m.taskScripts[name] +
			" replaced this command; in the Go version '" + cliname.Command + " " + name +
			"' is an alias of '" + cliname.Command + " " + form.Runs[0].Command +
			"', so the task runs as '" + cliname.Command + " task run " + name + "'", true
	case m.tasks[name]:
		return words, name, "", true
	}

	// clean:TARGET recreated the container of the target, which an alias
	// of the Go version does, unlike the clean of the whole project.
	if key == "clean" && target != "" && short {
		return words, "", "", true
	}

	if advice, changed := changedCommands[key]; changed {
		return nil, "", advice, true
	}

	if retired, found := shortform.FindRetired(key); found {
		return nil, "", retired.Instead, true
	}

	if short || m.knownCommand != nil && m.knownCommand(words) {
		return words, "", "", true
	}

	return nil, "", "", false
}

// migrateActions are the actions of database migrate that a task can
// stand for.
var migrateActions = []string{"deploy", "revert", "rebase", "log", "add", "verify"}

// shadowed tells whether the short form with the name of a task runs
// something else than the task. database migrate runs the db tasks, so
// they are not.
func (m *migrator) shadowed(task string) bool {
	action, found := strings.CutPrefix(task, "db-")

	return !found || !slices.Contains(migrateActions, action)
}

// taitoImage is an image of the Bash version in a CI workflow.
var taitoImage = regexp.MustCompile(`(?:ghcr\.io/)?taitounited/taito-cli:([A-Za-z0-9._-]+)`)

// toolsImage returns the taito-tools image that replaces an image of the
// Bash version with the tag: the variant of the cloud that the tag names.
func (m *migrator) toolsImage(tag string) string {
	variant := ToolsBase

	for _, cloud := range clouds {
		if strings.Contains(tag, cloud) {
			variant = cloud
		}
	}

	if strings.Contains(tag, "all") {
		variant = ToolsAll
	}

	return "ghcr.io/taitounited/taito-tools:" + variant + "-" + m.toolsVersion
}

// exportedSecret is the file of a secret that the Bash version exported
// for a Compose file of CI/CD: tmp/secrets/ENV/NAME, with the settings of
// the Bash version in the path.
var exportedSecret = regexp.MustCompile(`^(\s*file:\s*)(\S*tmp/secrets/)(\S+?)\s*$`)

// mountedSecret is the file of a secret of a task, after the migration.
var mountedSecret = regexp.MustCompile(
	`^\s*file:\s*\$\{` + SecretFilesVariable + `\}/([A-Za-z0-9._-]+)\s*$`,
)

// expand replaces the ${name} and $name references of text with the
// settings. It reports false when a reference has no setting.
func expand(text string, settings map[string]string) (string, bool) {
	complete := true
	expanded := simpleReference.ReplaceAllStringFunc(text, func(match string) string {
		name := strings.Trim(match, "${}")
		value, found := settings[name]
		complete = complete && found

		return value
	})

	return expanded, complete
}

var simpleReference = regexp.MustCompile(`\$\{[A-Za-z_][A-Za-z0-9_]*\}|\$[A-Za-z_][A-Za-z0-9_]*`)

// secretFile returns the line of a Compose file that mounts the exported
// file of a secret of the Bash version as the file of a secret of a task,
// and the secret, or "" when the line is not one or its path does not name
// a secret of every environment.
func (m *migrator) secretFile(line string) (string, string) {
	match := exportedSecret.FindStringSubmatch(strings.TrimRight(line, "\r\n"))

	if match == nil {
		return "", ""
	}

	alias := ""

	for _, environment := range slices.Sorted(maps.Keys(m.secretAliases)) {
		if environment == LocalEnvironment {
			continue
		}

		path, complete := expand(match[3], m.full[environment])
		_, name, found := strings.Cut(path, "/")
		found = found && complete

		switch secret := m.secretAliases[environment][name]; {
		case !found || secret == "" || alias != "" && secret != alias:
			return "", ""
		default:
			alias = secret
		}
	}

	if alias == "" {
		return "", ""
	}

	return match[1] + "${" + SecretFilesVariable + "}/" + alias, alias
}

// plan computes the edits of the project files and the checklist items
// about them, from the files as they are.
func (m *migrator) planEdits() []FileEdit {
	var edits []FileEdit

	for _, file := range slices.Sorted(maps.Keys(m.usage.files)) {
		scanned := m.usage.files[file]

		if scanned.kind == kindProse || scanned.kind == kindOther ||
			scanned.kind == kindTerraform ||
			m.chartFile(file) {
			continue
		}

		assigned := map[string]bool{}

		if scanned.kind == kindShell {
			assigned = assignedNames(scanned.lines)
		}

		var steps map[int]FileEdit

		if scanned.kind == kindWorkflow {
			trimmed := make([]string, len(scanned.lines))

			for index, line := range scanned.lines {
				trimmed[index] = strings.TrimRight(line, "\r\n")
			}

			steps = m.workflowEdits(file, trimmed)
		}

		for index, line := range scanned.lines {
			text := strings.TrimRight(line, "\r\n")
			changed := text

			// A line of a docker step that the migration converts, or keeps
			// as it is.
			if edit, found := steps[index]; found {
				if edit.Delete || edit.New != edit.Old {
					edits = append(edits, edit)
				}

				continue
			}

			if scanned.kind.runsCommands() && !scanned.comment[index] {
				changed = m.rewriteCalls(file, index+1, changed)
			}

			if scanned.kind == kindCompose {
				if mounted, _ := m.secretFile(changed); mounted != "" {
					changed = mounted
				}
			}

			if scanned.kind.renamesReferences() {
				changed = m.renameReferences(file, index+1, changed, assigned)
			}

			if scanned.kind.runsCommands() && !scanned.comment[index] {
				m.checkConfirmations(file, index+1, changed)
			}

			if scanned.kind == kindWorkflow {
				changed = taitoImage.ReplaceAllStringFunc(changed, func(image string) string {
					return m.toolsImage(taitoImage.FindStringSubmatch(image)[1])
				})
			}

			if changed != text {
				edits = append(
					edits,
					FileEdit{File: file, Line: index + 1, Old: text, New: changed},
				)
			}
		}
	}

	return append(edits, m.ignoreEdits()...)
}

// assignment is where a shell script sets a variable of its own: an
// assignment, a declaration, a for loop or a read.
var assignment = regexp.MustCompile(
	`(?:^|[;&|(]|\bthen|\bdo|\belse)\s*(?:(?:export|local|readonly|declare|typeset)\s+(?:-\w+\s+)*)?` +
		`([A-Za-z_][A-Za-z0-9_]*)(?:\+?=|\[)` +
		`|\b(?:local|declare|typeset)\s+(?:-\w+\s+)*([A-Za-z_][A-Za-z0-9_]*)\s*(?:$|;)` +
		`|\bfor\s+([A-Za-z_][A-Za-z0-9_]*)\s+in\b` +
		`|\bread\s+(?:-\w+\s+)*([A-Za-z_][A-Za-z0-9_]*)\s*(?:$|[;<|&])`,
)

// assignedNames are the variables that a shell script sets itself.
func assignedNames(lines []string) map[string]bool {
	assigned := map[string]bool{}

	for _, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}

		for _, match := range assignment.FindAllStringSubmatch(strings.TrimRight(line, "\r\n"), -1) {
			for _, name := range match[1:] {
				if name != "" {
					assigned[name] = true
				}
			}
		}
	}

	return assigned
}

// rewriteCalls rewrites the taito commands of a line, and puts those that
// it cannot rewrite on the checklist.
func (m *migrator) rewriteCalls(file string, number int, line string) string {
	found := m.calls(line)

	// From the last to the first, so that the ranges stay valid.
	for index := len(found) - 1; index >= 0; index-- {
		call := found[index]

		// A script of package.json that a task runs must not run the task.
		if file == "package.json" && call.problem == "" && call.task != "" {
			for script, line := range m.scripts.line {
				if line == number && m.taskScripts[call.task] == script {
					call.problem = "the script is what the task " + call.task +
						" runs, so the command would run the script again"
				}
			}
		}

		if call.problem != "" {
			m.checklist.add(ChecklistItem{
				ID:   fmt.Sprintf("call:%s:%s", file, strings.Join(call.words, "-")),
				Kind: ItemEdit,
				Title: "Replace the command 'taito " + strings.Join(call.words, " ") +
					"' of the Bash version",
				Uses: []Use{{File: file, Line: number, Text: strings.TrimSpace(line)}},
				Why:  call.problem,
				Do: "Rewrite the line with commands of the Go version (" + cliname.Command +
					" --help lists them), or remove the call.",
				Guide: guideCommands,
			})

			continue
		}

		line = line[:call.start] + m.confirmed(file, line, call) + line[call.end:]
	}

	return line
}

// renameReferences renames the references of a line to the settings whose
// names change. assigned are the variables that the file sets itself,
// which stay, with a checklist item.
func (m *migrator) renameReferences(
	file string,
	number int,
	line string,
	assigned map[string]bool,
) string {
	var renamed strings.Builder

	last := 0

	for _, match := range reference.FindAllStringSubmatchIndex(line, -1) {
		name := line[match[2]:match[3]]
		replacement, found := m.fileNames[name]

		if !found || replacement == name || escapedReference(line, match[0]) {
			continue
		}

		if assigned[name] {
			m.checklist.add(ChecklistItem{
				ID:    fmt.Sprintf("assigned:%s:%s", file, name),
				Kind:  ItemEdit,
				Title: "Check " + name + " in " + file + ", which the script sets itself",
				Uses:  []Use{{File: file, Line: number, Text: strings.TrimSpace(line)}},
				Why: "the script assigns " + name + ", so the migration cannot tell whether it reads " +
					"the setting of the Bash version, which is now " + replacement,
				Do: "If the script reads the setting of the project somewhere, read " + replacement +
					" there. Then rename the script's own variable, so that this item goes.",
				Guide: guideVariables,
			})

			continue
		}

		renamed.WriteString(line[last:match[2]])
		renamed.WriteString(replacement)

		last = match[3]
	}

	renamed.WriteString(line[last:])

	return renamed.String()
}

// IgnoredDirectory is the directory of a project where Taito keeps what is
// not committed: rendered files and the migration checklist. The rest of
// PartsDirectory, which it is in, holds the parts of the configuration.
const IgnoredDirectory = PartsDirectory + "/tmp"

// ignoreRule is the line of .gitignore for IgnoredDirectory.
const ignoreRule = "/" + IgnoredDirectory + "/"

// OldIgnoreRule reports whether a line of .gitignore ignores the whole of
// PartsDirectory, as the migrations of the first previews wrote it. Such a
// rule hides the parts of the configuration from Git.
func OldIgnoreRule(line string) bool {
	return slices.Contains(
		[]string{".taito", ".taito/", "/.taito", "/.taito/", ".taito/*", "/.taito/*"},
		strings.TrimSpace(line),
	)
}

// ignoreEdits adds IgnoredDirectory to .gitignore, in place of a rule that
// ignores all of PartsDirectory.
func (m *migrator) ignoreEdits() []FileEdit {
	data, err := os.ReadFile(filepath.Join(m.directory, ".gitignore"))

	if err != nil && !os.IsNotExist(err) {
		return nil
	}

	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")

	if len(data) == 0 {
		lines = nil
	}

	var edits []FileEdit

	for index, line := range lines {
		switch {
		case strings.TrimSpace(line) == ignoreRule:
			return nil
		case OldIgnoreRule(line):
			edits = append(
				edits,
				FileEdit{File: ".gitignore", Line: index + 1, Old: line, New: ignoreRule},
			)
		}
	}

	if len(edits) > 0 {
		return edits[:1]
	}

	return []FileEdit{{File: ".gitignore", Line: len(lines) + 1, New: ignoreRule}}
}

// ApplyEdits makes the edits in the files under directory. It fails,
// before it changes a file, when a line is not what the edit expects.
func ApplyEdits(directory string, edits []FileEdit) error {
	files := map[string][]FileEdit{}

	for _, edit := range edits {
		files[edit.File] = append(files[edit.File], edit)
	}

	contents := map[string]string{}

	for _, file := range slices.Sorted(maps.Keys(files)) {
		path := filepath.Join(directory, filepath.FromSlash(file))
		data, err := os.ReadFile(path)

		if err != nil && !os.IsNotExist(err) {
			return err
		}

		lines := strings.SplitAfter(string(data), "\n")

		if len(lines) > 0 && lines[len(lines)-1] == "" {
			lines = lines[:len(lines)-1]
		}

		for _, edit := range files[file] {
			if edit.Line > len(lines) {
				if len(lines) > 0 && !strings.HasSuffix(lines[len(lines)-1], "\n") {
					lines[len(lines)-1] += "\n"
				}

				lines = append(lines, edit.New+"\n")

				continue
			}

			text := strings.TrimRight(lines[edit.Line-1], "\r\n")

			if text != edit.Old {
				return fmt.Errorf("%s:%d changed while the migration ran", file, edit.Line)
			}

			if edit.Delete {
				lines[edit.Line-1] = ""
				continue
			}

			lines[edit.Line-1] = edit.New + strings.TrimPrefix(lines[edit.Line-1], text)
		}

		contents[file] = strings.Join(lines, "")
	}

	for _, file := range slices.Sorted(maps.Keys(contents)) {
		path := filepath.Join(directory, filepath.FromSlash(file))
		mode := os.FileMode(0o644)

		if info, err := os.Stat(path); err == nil {
			mode = info.Mode().Perm()
		}

		err := fsutil.WriteAtomic(path, mode, func(out io.Writer) error {
			_, err := io.WriteString(out, contents[file])
			return err
		})

		if err != nil {
			return err
		}
	}

	return nil
}
