package project

import (
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/cliname"
)

// directTask is a task that runs what a script of package.json ran,
// without the script.
type directTask struct {
	// directory is the working directory, relative to the project, or "".
	directory string
	// command is the command of the task, as a string, and steps are the
	// steps of a task that has several, as they are written to taito.yaml.
	command string
	steps   []any
}

// text is what the task runs, for its description.
func (task directTask) text() string {
	text := strings.TrimSuffix(task.command, " --")

	if len(task.steps) > 0 {
		text = "what the script of package.json ran, with its scripts at the same time"
	}

	if task.directory != "" {
		text += " in " + task.directory
	}

	return text
}

var (
	// plainWord is a word of a command that a shell reads as it is written.
	plainWord = regexp.MustCompile(`^[A-Za-z0-9_./:@=+,%-]+$`)
	// scriptRunner is a call of npm-run-all that runs scripts one after
	// another, where 'NAME {@}' passes the arguments on to the script.
	scriptRunner = regexp.MustCompile(
		`^(?:npm-run-all|run-s)((?: +(?:'[A-Za-z][\w:.-]* \{@\}'|[A-Za-z][\w:.-]*))+)(?: +--)?$`,
	)
	// parallelRunner is a call of npm-run-all that runs scripts at the
	// same time, where -c lets the others end when one fails.
	parallelRunner = regexp.MustCompile(
		`^(?:npm-run-all|run-p)((?: +(?:-[pc]+|--parallel|--continue-on-error))*)((?: +[A-Za-z][\w:.-]*)+)$`,
	)
	// shellCommands are words that do not start a command of a task.
	shellCommands = []string{"taito", "cd", "npm-run-all", "run-s", "run-p", "export", "exec"}
)

// bashScript tells whether a script of package.json is named for the Bash
// version, which ran taito-NAME and taito-host-NAME as the command NAME.
func bashScript(script string) bool { return strings.HasPrefix(script, "taito-") }

// directTask reads the body of a package.json script as a task: a command
// without shell syntax, npm run or npm-run-all with scripts, and those
// after cd DIRECTORY or chained with &&. It is false for anything else,
// such as a condition, a pipe, a setting or a command of the Bash version.
func (m *migrator) directTask(body string, depth int) (directTask, bool) {
	parts := strings.Split(body, "&&")

	for index := range parts {
		parts[index] = strings.TrimSpace(parts[index])
	}

	directory := ""

	if fields := strings.Fields(parts[0]); len(parts) > 1 && len(fields) == 2 && fields[0] == "cd" {
		directory = path.Clean(fields[1])

		if !plainWord.MatchString(fields[1]) || directory == "." || !filepath.IsLocal(directory) ||
			!isDirectory(filepath.Join(m.directory, filepath.FromSlash(directory))) {
			return directTask{}, false
		}

		parts = parts[1:]
	}

	if len(parts) == 1 {
		if task, parallel := m.parallelTask(nil, parts[0], directory); parallel {
			return task, true
		}

		return m.directCommand(parts[0], directory, depth)
	}

	if task, parallel := m.parallelTask(
		parts[:len(parts)-1],
		parts[len(parts)-1],
		directory,
	); parallel {
		return task, true
	}

	// A chain runs in a shell, which gives the arguments of the task to
	// the last command, as npm run did.
	for _, part := range parts {
		fields := strings.Fields(part)

		if !plainCommand(fields) ||
			directory == "" && len(fields) > 2 && fields[0] == "npm" && bashScript(fields[2]) {
			return directTask{}, false
		}
	}

	return directTask{directory: directory, command: strings.Join(parts, " && ")}, true
}

// parallelTask reads a call of npm-run-all that runs scripts at the same
// time, after commands without shell syntax, as the steps of a task: a
// script that is a task of its own runs as that task.
func (m *migrator) parallelTask(before []string, command, directory string) (directTask, bool) {
	match := parallelRunner.FindStringSubmatch(command)

	if match == nil ||
		!strings.HasPrefix(command, "run-p") && !strings.Contains(match[1], "p") {
		return directTask{}, false
	}

	steps := make([]any, 0, len(before)+1)

	for _, part := range before {
		if !plainCommand(strings.Fields(part)) {
			return directTask{}, false
		}

		steps = append(steps, part)
	}

	var entries []any

	for _, name := range strings.Fields(match[2]) {
		task := taskName(name)

		switch {
		case directory == "" && bashScript(name) && m.taskScripts[task] == name:
			entries = append(entries, map[string]any{"task": task})
		case directory == "" && bashScript(name):
			return directTask{}, false
		default:
			entries = append(entries, "npm run "+name)
		}
	}

	group := map[string]any{"parallel": entries}

	// npm-run-all stops the others at the first failure, without -c.
	if !strings.Contains(match[1], "c") {
		group["failFast"] = true
	}

	return directTask{directory: directory, steps: append(steps, group)}, true
}

// plainCommand tells whether the words are a command without shell syntax.
func plainCommand(fields []string) bool {
	if len(fields) == 0 || slices.Contains(shellCommands, fields[0]) ||
		strings.Contains(fields[0], "=") {
		return false
	}

	return !slices.ContainsFunc(fields, func(field string) bool {
		return !plainWord.MatchString(field)
	})
}

// directCommand reads one command of a script that runs in directory.
func (m *migrator) directCommand(command, directory string, depth int) (directTask, bool) {
	if match := scriptRunner.FindStringSubmatch(command); match != nil {
		var names []string

		passes := false

		for _, name := range strings.Fields(strings.ReplaceAll(match[1], "'", "")) {
			if name == "{@}" {
				passes = true
			} else {
				names = append(names, name)
			}
		}

		if len(names) == 1 {
			return m.directScript(names[0], directory, depth)
		}

		// With several scripts, the arguments would go to each of them.
		if passes {
			return directTask{}, false
		}

		runs := make([]string, len(names))

		for index, name := range names {
			if directory == "" && bashScript(name) {
				return directTask{}, false
			}

			runs[index] = "npm run " + name
		}

		return directTask{directory: directory, command: strings.Join(runs, " && ")}, true
	}

	fields := strings.Fields(command)

	if !plainCommand(fields) {
		return directTask{}, false
	}

	if fields[0] == "npm" && len(fields) >= 3 && fields[1] == "run" &&
		(len(fields) == 3 || len(fields) == 4 && fields[3] == "--") {
		return m.directScript(fields[2], directory, depth)
	}

	return directTask{directory: directory, command: strings.Join(fields, " ")}, true
}

// directScript is the task that runs the script name of the package.json
// in directory. A script of the package.json of the project is read as a
// task itself, so that a task does not need a script that goes.
func (m *migrator) directScript(name, directory string, depth int) (directTask, bool) {
	if directory == "" {
		if body, found := m.scripts.body[name]; found && depth < 3 {
			if task, direct := m.directTask(body, depth+1); direct {
				return task, true
			}
		}

		if bashScript(name) {
			return directTask{}, false
		}
	}

	return directTask{directory: directory, command: "npm run " + name + " --"}, true
}

// planDirectTasks decides which tasks run what their script ran, and
// lists on the checklist the scripts that are left for a person: those to
// delete, and those to turn into tasks by hand.
func (m *migrator) planDirectTasks() {
	m.directTasks = map[string]directTask{}

	var replaced, kept []string

	existing := m.writtenConfiguration()

	for _, name := range slices.Sorted(maps.Keys(m.taskScripts)) {
		script := m.taskScripts[name]

		if !bashScript(script) {
			continue
		}

		// A taito.yaml that is there and runs the script keeps it: the
		// migration does not write that file again without --force, and the
		// script must not be listed for deletion under a task that needs it.
		if task, direct := m.directTask(m.scripts.body[script], 0); direct &&
			!wordIn(existing, script) {
			m.directTasks[name] = task

			replaced = append(replaced, script)
		} else {
			kept = append(kept, script)
		}
	}

	if len(replaced) > 0 {
		uses, running := m.scriptUses(replaced)
		remove := "delete the scripts from package.json: npm pkg delete " + scriptKeys(
			replaced,
		) + "."
		do := "D" + remove[1:]

		if running {
			do = "First change the other lines that are listed here, which name one of the scripts, to run " +
				"the task, such as '" + cliname.Command + " NAME'. Then " + remove
		}

		m.checklist.add(ChecklistItem{
			ID:    "task-scripts-delete",
			Kind:  ItemEdit,
			Title: "Delete the package.json scripts that tasks replaced",
			Uses:  uses,
			Why: "the tasks of taito.yaml run what these scripts ran, without the scripts, so nothing in " +
				"the Go version reads them; the migration does not delete lines of package.json",
			Do:    do,
			Guide: guideTasks,
		})
	}

	if len(kept) > 0 {
		uses, _ := m.scriptUses(kept)

		m.checklist.add(ChecklistItem{
			ID:    "task-scripts-rewrite",
			Kind:  ItemEdit,
			Title: "Move the package.json scripts of the Bash version into tasks",
			Uses:  uses,
			Why: "their tasks still run them with npm run: each has a condition, a pipe, a setting, a " +
				"command of the Bash version or scripts run in parallel, which the migration does not " +
				"turn into the command of a task",
			Do: "For each script, write what it runs under its task in taito.yaml, with command and " +
				"workingDirectory, or as commands with task and parallel steps, and \"$@\" where the arguments " +
				"of the task belong; check it with '" + cliname.Command +
				" NAME --plan'; then delete the script. A script that the project keeps for itself is " +
				"renamed without the taito- prefix, and the task runs it under the new name.",
			Guide: guideTasks,
		})
	}
}

// scriptKeys are the keys of the scripts for npm pkg.
func scriptKeys(scripts []string) string {
	keys := make([]string, len(scripts))

	for index, script := range scripts {
		keys[index] = `"scripts.` + script + `"`
	}

	return strings.Join(keys, " ")
}

// scriptUses returns the lines of package.json that define the scripts,
// and after them the lines of the project files that name one of them.
// running tells whether there are such lines.
func (m *migrator) scriptUses(scripts []string) (uses []Use, running bool) {
	defined := map[int]bool{}

	for _, script := range scripts {
		uses = append(uses, m.scripts.use(script))
		defined[m.scripts.line[script]] = true
	}

	names := make([]string, len(scripts))

	for index, script := range scripts {
		names[index] = regexp.QuoteMeta(script)
	}

	named := regexp.MustCompile(`(?:^|[^\w:.-])(?:` + strings.Join(names, "|") + `)(?:[^\w:.-]|$)`)

	for _, file := range slices.Sorted(maps.Keys(m.usage.files)) {
		for index, line := range m.usage.files[file].lines {
			if file == "package.json" && defined[index+1] || !named.MatchString(line) {
				continue
			}

			uses = append(uses, Use{File: file, Line: index + 1, Text: strings.TrimSpace(line)})
			running = true
		}
	}

	return uses, running
}

// largeConfiguration is the number of lines from which the migration asks
// whether taito.yaml should be split into parts.
const largeConfiguration = 150

// partsItem asks, for a large taito.yaml, whether the project keeps it as
// one file or splits it into parts. A project that has parts has decided.
func (m *migrator) partsItem(document []byte) {
	lines := strings.Count(string(document), "\n")
	parts, _ := filepath.Glob(filepath.Join(m.directory, PartsDirectory, "*.y*ml"))
	environments, _ := filepath.Glob(
		filepath.Join(m.directory, PartsDirectory, environmentsKey, "*.y*ml"),
	)

	if lines < largeConfiguration || len(parts)+len(environments) > 0 {
		return
	}

	m.checklist.add(ChecklistItem{
		ID:    "config-parts",
		Kind:  ItemDecide,
		Title: "Decide whether to keep taito.yaml as one file or split it into parts",
		Why: "the migration writes one taito.yaml, which has " + strconv.Itoa(
			lines,
		) + " lines here; a " +
			"section or an environment can also be in a file of its own in " + PartsDirectory +
			", such as " + PartsDirectory + "/databases.yaml, and which way reads better is up to the " +
			"people of the project",
		Do: "Ask the owner of the project; do not choose for them. To split, wait until '" +
			cliname.Command + " config migrate --check' passes, move each chosen section with its key " +
			"to " + PartsDirectory + "/SECTION.yaml, and run '" + cliname.Command + " config validate'. " +
			"Mark this as done either way.",
		Guide: guideParts,
	})
}

// cleanupItem asks for a look at what the migration carried over and
// only the Bash version needed. The migration converts the project as it
// is, so that it keeps working, and a person decides what goes.
func (m *migrator) cleanupItem() {
	why := "the migration converts the project as it is, so that every command keeps working, " +
		"and so it keeps what existed only for the Bash version: files and scripts of the " +
		"project template, tasks that an alias of the Bash version duplicated, and resources " +
		"that the scripts of the old pipeline created outside Terraform"

	if len(m.testTasks) > 0 {
		why += ". The tasks " + joinAnd(
			prefixEach("test-", slices.Sorted(maps.Keys(m.testTasks))),
		) +
			" list the suites themselves, so nothing reads the test-suites files, and a test.sh " +
			"that only passes the suite on can go with them; the 'sleep 5' of the remote test " +
			"tasks waited for the services, which health checks in the Compose file do better; " +
			"and each got every secret file that the Compose file mounts, also those that its " +
			"service does not read"
	}

	m.checklist.add(ChecklistItem{
		ID:    "cleanup",
		Kind:  ItemDecide,
		Title: "Remove what only the Bash version needed",
		Why:   why,
		Do: "When the other items are done and the project works, go through the list of the " +
			"guide and remove what the project does not use, a commit at a time. Check a task " +
			"with '" + cliname.Command + " NAME --plan' after changing it. Then mark this as done.",
		Guide: guideCleanup,
	})
}

// wordIn tells whether text names the script, as a word of its own.
func wordIn(text, script string) bool {
	return regexp.MustCompile(`(?:^|[^\w:.-])` + regexp.QuoteMeta(script) + `(?:[^\w:.-]|$)`).
		MatchString(text)
}

// writtenConfiguration is the text of the taito.yaml of the project and
// its parts, or "" before the migration has written it.
func (m *migrator) writtenConfiguration() string {
	files, _ := filepath.Glob(filepath.Join(m.directory, PartsDirectory, "*.y*ml"))

	var text strings.Builder

	for _, file := range append([]string{filepath.Join(m.directory, ConfigName)}, files...) {
		data, _ := os.ReadFile(file)
		text.Write(data)
		text.WriteByte('\n')
	}

	return text.String()
}
