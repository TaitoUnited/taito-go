package project

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/cliname"
	"github.com/TaitoUnited/taito-go/internal/shortform"
	"github.com/TaitoUnited/taito-go/internal/terraform"
)

// packageScripts are the scripts of the package.json of the project.
type packageScripts struct {
	// names are the names of the scripts, in name order.
	names []string
	body  map[string]string
	// line is the line of package.json that defines a script, by name.
	line map[string]int
}

// readPackageScripts reads the scripts of package.json in directory.
func readPackageScripts(directory string) packageScripts {
	scripts := packageScripts{body: map[string]string{}, line: map[string]int{}}
	data, err := os.ReadFile(filepath.Join(directory, "package.json"))

	if err != nil {
		return scripts
	}

	var manifest struct {
		Scripts map[string]string `json:"scripts"`
	}

	if json.Unmarshal(data, &manifest) != nil {
		return scripts
	}

	scripts.body = manifest.Scripts
	scripts.names = slices.Sorted(maps.Keys(manifest.Scripts))

	for index, line := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimSpace(line)

		for name := range manifest.Scripts {
			key, _ := json.Marshal(name)

			if strings.HasPrefix(trimmed, string(key)+":") && scripts.line[name] == 0 {
				scripts.line[name] = index + 1
			}
		}
	}

	return scripts
}

// use returns the line of package.json that defines the script.
func (scripts packageScripts) use(name string) Use {
	return Use{
		File: "package.json",
		Line: scripts.line[name],
		Text: `"` + name + `": ` + scripts.body[name],
	}
}

// conventionScripts are the commands of the Bash version that did nothing
// but run the script of package.json with their name, as lint ran the
// script lint, and lint:client the script lint:client.
var conventionScripts = []string{
	"lint", "unit", "test", "e2e", "analyze", "docs", "types", "scan", "develop",
	"check-code", "check-deps", "check-size", "check-licenses", "code-check", "dep-check",
	"size-check",
}

// taskName returns the name of the task of a package.json script that the
// Bash version ran as a command, or "": a taito-NAME or taito-host-NAME
// script, which replaced or made the command NAME, and a script named like
// a command that only ran its script. The colons of a script name, which
// the Bash version read as the target and the environment of the command,
// become dashes, as a colon starts the address of a short form.
func taskName(script string) string {
	name, prefixed := strings.CutPrefix(script, "taito-host-")

	if !prefixed {
		name, prefixed = strings.CutPrefix(script, "taito-")
	}

	command, _, _ := strings.Cut(name, ":")

	if !prefixed && !slices.Contains(conventionScripts, command) {
		return ""
	}

	return strings.ReplaceAll(name, ":", "-")
}

// testTask is the task that runs the test suites of a target, as util
// test of the Bash version did.
type testTask struct {
	// target is the directory of the target, and suites the suites of its
	// test-suites file.
	target string
	suites []string
	// executable is ./test.sh or ./test.
	executable string
	// file is the Compose file of CI/CD and service the service that runs
	// the tests against a remote environment, or "" when the file has no
	// such service. local is the service of the Compose file of local.
	file, service, local string
}

var suiteName = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// testTasks finds the targets that util test of the Bash version ran
// tests for: a directory with a test-suites file and a test.sh or test
// executable. Against a remote environment it ran the suites in the
// service PROJECT-TARGET-cicd of docker-compose-cicd.yaml, or
// PROJECT-TARGET-test of docker-compose-test.yaml, and locally in the
// running container of the target.
func (m *migrator) findTestTasks() map[string]testTask {
	tasks := map[string]testTask{}
	local := m.full[LocalEnvironment]
	project := local["taito_project"]
	targets := map[string]bool{}

	for _, variables := range m.full {
		for _, target := range strings.Fields(
			variables["taito_targets"] + " " + variables["taito_containers"],
		) {
			targets[target] = true
		}
	}

	for _, target := range slices.Sorted(maps.Keys(targets)) {
		directory := filepath.Join(m.directory, target)
		data, err := os.ReadFile(filepath.Join(directory, "test-suites"))

		if err != nil || !ValidName(target) || !ValidName(project) {
			continue
		}

		task := testTask{target: target, suites: strings.Fields(string(data))}

		switch {
		case isFile(filepath.Join(directory, "test.sh")):
			task.executable = "./test.sh"
		case isFile(filepath.Join(directory, "test")):
			task.executable = "./test"
		}

		if task.executable == "" || len(task.suites) == 0 ||
			slices.ContainsFunc(
				task.suites,
				func(suite string) bool { return !suiteName.MatchString(suite) },
			) {
			continue
		}

		file, suffix := "", ""

		for _, candidate := range [][2]string{
			{"docker-compose-test.yaml", "-test"}, {"docker-compose-cicd.yaml", "-cicd"},
		} {
			if isFile(filepath.Join(m.directory, candidate[0])) {
				file, suffix = candidate[0], candidate[1]
			}
		}

		if container := project + "-" + target + suffix; file != "" &&
			strings.Contains(m.usage.text(file), container) {
			task.file, task.service = file, container
		}

		if strings.Contains(m.usage.text(legacyComposeFile), project+"-"+target+":") {
			task.local = project + "-" + target
		}

		if task.service != "" || task.local != "" {
			tasks[target] = task
		}
	}

	return tasks
}

// mountedSecrets finds the secrets that each Compose file mounts from the
// files that the Bash version exported for CI/CD, before or after the
// migration renamed them.
func (m *migrator) mountedSecrets() map[string][]string {
	mounted := map[string][]string{}

	for _, file := range m.usage.paths(kindCompose) {
		for _, line := range m.usage.files[file].lines {
			alias := ""

			if match := mountedSecret.FindStringSubmatch(
				strings.TrimRight(line, "\r\n"),
			); match != nil {
				alias = match[1]
			} else {
				_, alias = m.secretFile(line)
			}

			if alias != "" && !slices.Contains(mounted[file], alias) {
				mounted[file] = append(mounted[file], alias)
			}
		}
	}

	return mounted
}

// planTasks decides the tasks of the project: the scripts of package.json
// that the Bash version ran as commands, the test suites of the targets,
// and install.
func (m *migrator) planTasks() {
	m.tasks = map[string]bool{}
	m.taskScripts = map[string]string{}
	m.testTasks = m.findTestTasks()

	for target := range m.testTasks {
		m.tasks["test-"+target] = true
	}

	for _, script := range m.scripts.names {
		name := taskName(script)

		switch {
		case name == "":
		case !ValidName(name):
			m.checklist.add(ChecklistItem{
				ID:    "task-name:" + script,
				Kind:  ItemEdit,
				Title: "Write a task for the package.json script " + script,
				Uses:  []Use{m.scripts.use(script)},
				Why:   "the Bash version ran the script as a command, but " + name + " is not a valid task name",
				Do: "Add a task with a name of lower-case letters, digits, dots, dashes and underscores " +
					"that runs 'npm run " + script + "', then rename the script so that this item goes.",
				Guide: guideTasks,
			})
		case m.tasks[name] && m.taskScripts[name] == "":
			// The test suites of the target have a task of their own.
		case m.taskScripts[name] != "" && strings.HasPrefix(m.taskScripts[name], "taito-"):
			// taito-NAME won over taito-host-NAME and over NAME.
		default:
			m.tasks[name] = true
			m.taskScripts[name] = script
		}
	}

	if m.installScript() != "" && !m.tasks["install"] {
		m.tasks["install"] = true
	}

	m.planDirectTasks()
	m.noteAmbiguousTasks()

	for _, name := range slices.Sorted(maps.Keys(m.tasks)) {
		form, found := shortform.Find(name)

		// database migrate runs the db tasks, so they are not shadowed.
		if !found || strings.HasPrefix(name, "db-") && m.taskScripts[name] != "" &&
			slices.Contains(
				[]string{"deploy", "revert", "rebase", "log", "add", "verify"},
				name[3:],
			) {
			continue
		}

		m.checklist.add(ChecklistItem{
			ID:    "task-shadowed:" + name,
			Kind:  ItemDecide,
			Title: "Decide how to run the task " + name + ", which has the name of a command",
			Uses:  []Use{m.scripts.use(m.taskScripts[name])},
			Why: "in the Bash version the script " + m.taskScripts[name] + " replaced the command " + name +
				"; in the Go version '" + cliname.Command + " " + name + "' is an alias of '" +
				cliname.Command + " " + form.Runs[0].Command + "', which wins over a task",
			Do: "Run the task with '" + cliname.Command + " task run " + name + "', or rename it under tasks " +
				"in taito.yaml, such as " + name + "-project, and update the documentation of the project.",
			Guide: guideTasks,
		})
	}
}

// noteAmbiguousTasks names the pairs of tasks that an address cannot tell
// apart, such as release and release-prod, where release:prod is refused.
func (m *migrator) noteAmbiguousTasks() {
	for _, task := range slices.Sorted(maps.Keys(m.tasks)) {
		for _, environment := range m.listed {
			name, found := strings.CutSuffix(task, "-"+environment)

			if !found || !m.tasks[name] {
				continue
			}

			address := cliname.Command + " " + name + ":" + environment

			m.noteWith(
				noteDetail{guide: guideTasks},
				NoteReview,
				"tasks",
				"'"+address+"' is refused, because it can mean the task "+name+" in "+environment+
					" and the task "+task+"; run them with '"+cliname.Command+" task run --env "+
					environment+" "+name+"' and '"+cliname.Command+" "+task+"', or rename one",
				"",
			)
		}
	}
}

// installScript is the shell command of the task install: npm install,
// then the install-dev script, or install-ci in CI/CD, as the install
// command of the Bash version ran them. It is "" for a project without
// those scripts. The scripts got no arguments, and with a condition at
// its end the task refuses them.
func (m *migrator) installScript() string {
	_, dev := m.scripts.body["install-dev"]
	_, ci := m.scripts.body["install-ci"]

	switch {
	case dev && ci:
		return `npm install && if [ "${CI:-}" = true ]; ` +
			`then npm run install-ci; else npm run install-dev; fi`
	case dev:
		return "npm install && npm run install-dev"
	case ci:
		return `npm install && if [ "${CI:-}" = true ]; ` +
			`then npm run install-ci; fi`
	}

	return ""
}

// tasksSection writes the tasks of an environment. They are the same in
// every environment, but for the test suites, which run in the running
// container of the target in local and in a service of the Compose file of
// CI/CD elsewhere.
func (m *migrator) tasksSection(environment string, full map[string]string) map[string]any {
	tasks := map[string]any{}
	npm := "npm"

	if full["taito_npm_use_yarn"] == "true" {
		npm = "yarn"
	}

	for name, script := range m.taskScripts {
		tasks[name] = map[string]any{
			"description": "Runs the package.json script " + script,
			"command":     npm + " run " + script + " --",
		}

		direct, found := m.directTasks[name]

		if !found {
			continue
		}

		task := map[string]any{"description": "Runs " + direct.text()}

		switch {
		case len(direct.steps) > 0:
			task["commands"] = direct.steps
		case npm != "npm" && strings.HasPrefix(direct.command, "npm run "):
			task["command"] = npm + strings.TrimPrefix(direct.command, "npm")
		default:
			task["command"] = direct.command
		}

		if direct.directory != "" {
			task["workingDirectory"] = direct.directory
		}

		tasks[name] = task
	}

	if script := m.installScript(); script != "" && m.taskScripts["install"] == "" {
		tasks["install"] = map[string]any{
			"description": "Installs the libraries of the project on this computer",
			"command":     script,
		}
	}

	for target, test := range m.testTasks {
		// The suites whose names contain the first argument run, with the
		// second argument as the test filter.
		script := `filter="${1:-}"; for suite in ` + strings.Join(test.suites, " ") + `; do ` +
			`case "$suite" in *"$filter"*) echo "TEST ` + target + ` suite=$suite"; ` +
			test.executable + ` "$suite" ${2:+"$2"} || exit 1;; esac; done`
		task := map[string]any{
			"description": "Runs the test suites of " + target + "/test-suites",
			"command":     script,
		}

		switch {
		case environment == LocalEnvironment && test.local != "":
			task["compose"] = map[string]any{"service": test.local, "exec": true}
		case environment != LocalEnvironment && test.service != "":
			task["compose"] = map[string]any{"service": test.service, "files": []any{test.file}}
			task["command"] = "sleep 5; " + script

			if secrets := m.mounted[test.file]; len(secrets) > 0 {
				files := map[string]any{}

				for _, secret := range secrets {
					files[secret] = secret
				}

				task["secretFiles"] = files
			}
		default:
			continue
		}

		tasks["test-"+target] = task
	}

	if len(m.testTasks) > 0 && environment != LocalEnvironment {
		m.checklist.add(ChecklistItem{
			ID:    "test-tasks",
			Kind:  ItemDecide,
			Title: "Run the test tasks once against a remote environment",
			Why: "the tasks " + joinAnd(
				prefixEach("test-", slices.Sorted(maps.Keys(m.testTasks))),
			) +
				" stand for 'util test' of the Bash version, which also tagged the image " +
				"PROJECT-TARGET-tester:latest for the Compose service, passed the test_all_* and " +
				"test_TARGET_* settings to the container, and exported the secrets of CI/CD to " +
				"tmp/secrets/ENV. The tasks mount the secrets from ${" + SecretFilesVariable +
				"} instead, and leave the image and the settings to the Compose file",
			Do: "Run '" + cliname.Command + " test:TARGET:ENV --plan', then without --plan where the " +
				"images exist. Docker must see the directory of " + SecretFilesVariable +
				": run " + cliname.Command + " on the CI runner itself, not in a container that uses the " +
				"Docker engine of the runner.",
			Guide: guideTests,
		})
	}

	if len(tasks) > 0 {
		m.note(
			NoteMapped,
			"tasks",
			"the package.json scripts that the Bash version ran as commands (taito-NAME, taito-host-NAME and "+
				"the lint, unit and test conventions), install, and the test suites of the targets",
			environment,
		)
	}

	return tasks
}

// prefixEach returns names with prefix before each.
func prefixEach(prefix string, names []string) []string {
	prefixed := make([]string, len(names))

	for index, name := range names {
		prefixed[index] = prefix + name
	}

	return prefixed
}

// bashTerraformVariables returns the input variables that the terraform
// plugin of the Bash version passed to the module in directory, by name:
// every setting with an underscore in its name, the lists of the storage
// settings, and the settings that end in s as lists when the module
// declares lists.
func bashTerraformVariables(settings map[string]string, directory string) map[string]string {
	environ := make([]string, 0, len(settings))

	for _, name := range slices.Sorted(maps.Keys(settings)) {
		environ = append(environ, name+"="+settings[name])
	}

	variables := map[string]string{}

	for _, entry := range terraform.LegacyEnvironment(environ, directory) {
		if name, value, found := strings.Cut(entry, "="); found {
			if variable, passed := strings.CutPrefix(name, "TF_VAR_"); passed {
				variables[variable] = value
			}
		}
	}

	return variables
}

// BashTerraformVariables returns the input variables that the Bash
// version passed to the Terraform module in directory with the settings.
func BashTerraformVariables(settings map[string]string, directory string) map[string]string {
	return bashTerraformVariables(settings, directory)
}

// terraformList reads a list that the Bash version passed to Terraform,
// such as ["a", "b"], as a list of taito.yaml.
func terraformList(value string) any {
	var list []any

	if err := json.Unmarshal([]byte(value), &list); err != nil {
		return value
	}

	if list == nil {
		list = []any{}
	}

	return list
}
