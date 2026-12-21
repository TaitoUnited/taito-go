package project

import (
	"cmp"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/cliname"
)

// A migration writes a taito.yaml that the Go version reads alone: typed
// sections, the variables that project files read, the images, deployments
// and tasks that the plugins of the Bash version stood for, and no legacy
// section. What it cannot derive goes on the checklist.

// envName stands for ${env.name} in the values that the migration writes
// itself, until the document is rendered: the values of taito-config.sh
// are escaped on the way, and these must not be.
const envName = "ZZTAITOENVNAMEZZ"

// cleanState is what a migration without a legacy section collects.
type cleanState struct {
	// full are the settings of each environment and sample, before the
	// settings that only the Bash version reads are dropped.
	full map[string]map[string]string
	// raw are the names of every setting that taito-config.sh sets,
	// those that the migration does not copy included, such as
	// credentials.
	raw map[string]bool
	// usage is what the project files read and run.
	usage *projectUsage
	// names are the TAITO_* values that stand for settings.
	names renames
	// needed are the variables of the settings that project files read,
	// by setting, and fileNames the new name of every setting whose
	// references the migration renames.
	needed, fileNames map[string]string
	// consumed are the settings that a section of taito.yaml stands for.
	consumed map[string]bool
	// leftover are the settings that no section took.
	leftover map[string]bool
	// checklist collects what a person must still do.
	checklist checklist
	// scripts are the scripts of package.json.
	scripts packageScripts
	// tasks are the names of the tasks that the migration writes.
	tasks map[string]bool
	// taskScripts are the scripts of package.json that tasks run, by task.
	taskScripts map[string]string
	// directTasks are the tasks that run what their script ran, without
	// the script, by task.
	directTasks map[string]directTask
	// testTasks are the targets whose test suites become a task.
	testTasks map[string]testTask
	// modules are the Terraform modules of the project, by name.
	modules map[string]terraformModuleFiles
	// secretAliases are the names of the secrets of taito.yaml, by
	// environment and by their name in the Bash version.
	secretAliases map[string]map[string]string
	// mounted are the secrets that Compose files mount from the
	// directory of a task, by Compose file.
	mounted map[string][]string
	// edits are the mechanical edits of the project files.
	edits []FileEdit
	// knownCommand tells whether the Go version has the long command of
	// the words.
	knownCommand func(words []string) bool
	// toolsVersion is the version of the taito-tools image for CI
	// workflows.
	toolsVersion string
	// helmSet tells that the Helm release renders HelmSetFile.
	helmSet bool
	// missingPasswords are the environments of each database whose user
	// has no password setting; see missingPassword.
	missingPasswords map[string][]string
	// ciCalls are the commands of the docker steps of the workflows that
	// the migration converted, by the uses line of the step.
	ciCalls []Use
}

// pluginList is the taito_plugins of an environment as the list that the
// plugin checks read.
func pluginList(variables map[string]string) []any {
	var plugins []any

	for _, plugin := range strings.Fields(variables["taito_plugins"]) {
		plugins = append(plugins, plugin)
	}

	return plugins
}

// prepareClean reads the project files and decides what does not depend
// on one environment: the names, the variables, the tasks and the edits.
// environments are the environments and the samples of the patterns.
func (m *migrator) prepareClean(runs map[string]LegacyRun) {
	m.checklist = checklist{}
	m.consumed = map[string]bool{}
	m.proxyInstances = map[string]map[string]string{}
	m.leftover = map[string]bool{}
	m.raw = map[string]bool{}
	m.names = planNames(m.full, m.otherSamples())

	for _, run := range runs {
		for name := range run.Variables {
			m.raw[name] = true
		}
	}

	for _, sample := range m.logic.samples {
		for _, run := range sample.runs {
			for name := range run.Variables {
				m.raw[name] = true
			}
		}
	}

	m.secretAliases = map[string]map[string]string{}

	for environment, variables := range m.full {
		mapping := quiet(m, func() secretMapping {
			unmapped := m.unmappedSecrets

			defer func() { m.unmappedSecrets = unmapped }()

			return m.secrets(environment, variables, pluginList(variables))
		})
		m.secretAliases[environment] = mapping.aliases
	}

	m.scripts = readPackageScripts(m.directory)
	m.modules = terraformModules(m.directory)
	m.mounted = m.mountedSecrets()
	m.decideVariables()
	m.emptyVariables = m.emptyDefaults()
	m.rendered = map[string]bool{}
	m.renderedKinds = map[string]string{}

	if slices.ContainsFunc(slices.Collect(maps.Values(m.full)), func(full map[string]string) bool {
		_, set := full["taito_branch"]
		return set
	}) {
		m.noteWith(
			noteDetail{guide: guideVariables},
			NoteMapped,
			"taito_branch",
			"written for each environment that reads it, as the Bash version set it: the "+
				"taito_env of the environment, master for prod and empty for local",
			"",
		)
	}

	m.planTasks()
	m.edits = m.planEdits()

	helmSet, rendered := m.helmSetEdits()
	m.edits = append(m.edits, helmSet...)
	m.helmSet = rendered
	m.checkUses()
	m.checkSourceCalls()
	m.checkBashReferences()
	m.checkLeftovers()
	m.checkCredentials()
}

// otherSamples are the environment names of the evaluated samples whose
// pattern the migration does not write, by sample: taito_env and
// taito_target_env. The patterns that are left out on purpose do not
// count.
func (m *migrator) otherSamples() map[string]map[string]string {
	others := map[string]map[string]string{}
	left := m.leftOut()

	for _, sample := range m.logic.samples {
		if sample.problem != nil || slices.Contains(left, sample.pattern) {
			continue
		}

		for name, run := range sample.runs {
			if _, written := m.full[name]; written {
				continue
			}

			others[name] = map[string]string{}

			for _, setting := range []string{"taito_env", "taito_target_env"} {
				if value, set := run.Variables[setting]; set {
					others[name][setting] = value
				}
			}
		}
	}

	return others
}

// keptWhere names where a setting that project files read is kept.
func (m *migrator) keptWhere() string {
	if m.cleanMode {
		return "under variables, as default_password,"
	}

	return "in legacy.variables"
}

var plainName = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// fullSettings returns the settings of an environment that project files
// may read: those that the migration keeps, taito_env and taito_target_env,
// which the Bash version set for every command, and the variables of
// taito-config.sh that are not settings of plugins, such as dockerfile,
// which a Compose file reads all the same.
func (m *migrator) fullSettings(
	environment string,
	kept map[string]string,
	run LegacyRun,
) map[string]string {
	full := maps.Clone(kept)

	if full == nil {
		full = map[string]string{}
	}

	for name, value := range run.Variables {
		if _, set := full[name]; set || !plainName.MatchString(name) || LegacyVariable(name) ||
			strings.HasPrefix(name, "taito_") || credentialSetting(name) || secretValue(value) {
			continue
		}

		quiet(m, func() bool {
			if portable, ok := m.portable(name, value, environment); ok {
				full[name] = portable
			}

			return true
		})
	}

	for _, name := range []string{"taito_env", "taito_target_env"} {
		if full[name] == "" {
			full[name] = cmp.Or(run.Variables[name], environment)
		}
	}

	// The Bash version set taito_branch while a command ran, from
	// taito_env. A project that reads it gets it as a setting of each
	// environment, which becomes a variable or an input of a module.
	if m.usage != nil && len(m.usage.reads("taito_branch")) > 0 {
		full["taito_branch"] = BashBranch(full["taito_env"])
	}

	return full
}

// differs tells whether the project has a setting named other whose
// value is not that of setting in some environment.
func (m *migrator) differs(setting, other string) bool {
	for _, variables := range m.full {
		if value, set := variables[other]; set && value != variables[setting] {
			return true
		}
	}

	return false
}

// settingNames are the names of the settings of every environment.
func (m *migrator) settingNames() []string {
	names := map[string]bool{}

	for _, variables := range m.full {
		for name := range variables {
			names[name] = true
		}
	}

	return slices.Sorted(maps.Keys(names))
}

// decideVariables decides which settings become variables: those that a
// Compose file, a values file, a shell script or a script of package.json
// refers to as ${name}, under the old or the new name, those with the
// taito_ prefix that another file names, and the input variables of the
// Terraform modules.
func (m *migrator) decideVariables() {
	settings := m.settingNames()
	m.needed = map[string]string{}
	m.fileNames = maps.Clone(m.names.to)

	need := func(setting string) {
		taken := func(name string) bool { return m.differs(setting, name) }

		if name, ok := m.names.variable(setting, taken); ok {
			m.needed[setting] = name
			m.fileNames[setting] = name
		}
	}

	// A line that mounts the exported file of a secret is rewritten as a
	// whole, so what it reads does not count.
	refers := func(name string) bool {
		return slices.ContainsFunc(m.usage.refers(name), func(use Use) bool {
			if m.usage.files[use.File].kind != kindCompose {
				return true
			}

			mounted, _ := m.secretFile(use.Text)

			return mounted == ""
		})
	}

	for _, setting := range settings {
		renamed := m.names.renamed(setting)

		switch {
		case provided(renamed):
		case refers(setting):
			need(setting)
		case renamed != setting && refers(renamed):
			need(setting)
		case strings.HasPrefix(setting, "taito_") && len(m.otherUses(setting)) > 0:
			need(setting)
		}
	}

	// The files of the Helm release read these, whether a project file
	// does or not.
	for _, setting := range m.helmSettings() {
		if m.needed[setting] == "" {
			need(setting)
		}
	}

	for _, setting := range slices.Sorted(maps.Keys(m.names.problems)) {
		uses := slices.Concat(m.usage.refers(setting), m.otherUses(setting))
		m.checklist.add(ChecklistItem{
			ID:    "name:" + setting,
			Kind:  ItemEdit,
			Title: "Give " + setting + " a name that taito.yaml accepts",
			Uses:  uses,
			Why: "it cannot be a variable under the name " + m.names.renamed(
				setting,
			) + ": " + m.names.problems[setting],
			Do: "Add the value under variables with a name of your choice and read that name in the " +
				"files. The item goes when no file reads " + setting + ".",
			Guide: guideVariables,
		})
	}
}

// arrives tells whether a Terraform module gets the input variable
// without configuration: the lower-case name of the TAITO_* value that
// stands for the setting of the same name.
func (m *migrator) arrives(variable string) bool {
	value, found := m.names.to[variable]

	return found && strings.ToLower(value) == variable
}

// otherUses are the lines that name a setting in files whose references
// the migration does not rename: source code and CI workflows.
func (m *migrator) otherUses(setting string) []Use {
	var uses []Use

	for _, use := range m.usage.reads(setting) {
		if kind := m.usage.files[use.File].kind; kind == kindOther || kind == kindWorkflow {
			uses = append(uses, use)
		}
	}

	return uses
}

// checkUses puts on the checklist the lines that the migration does not
// edit: settings that source code names, settings that describe a running
// command of the Bash version, credentials that were not copied, and
// documentation that shows the commands of the Bash version.
func (m *migrator) checkUses() {
	edited := map[Use]string{}

	for _, edit := range m.edits {
		edited[Use{File: edit.File, Line: edit.Line}] = edit.New
	}

	// still tells whether the line of use names word after the edits.
	still := func(use Use, word string) bool {
		text, changed := edited[Use{File: use.File, Line: use.Line}]

		if !changed {
			return true
		}

		return slices.Contains(projectWord.FindAllString(text, -1), word)
	}

	for _, setting := range m.settingNames() {
		renamed := cmp.Or(m.fileNames[setting], m.names.renamed(setting))

		for _, use := range m.otherUses(setting) {
			if !strings.HasPrefix(setting, "taito_") {
				continue
			}

			m.checklist.add(ChecklistItem{
				ID:    fmt.Sprintf("reads:%s:%s", use.File, setting),
				Kind:  ItemEdit,
				Title: "Read " + renamed + " instead of " + setting + " in " + use.File,
				Uses:  []Use{use},
				Why: "the migration renames references only in Compose files, values files, shell scripts and " +
					"package.json, where ${" + setting + "} can mean nothing else",
				Do: "Replace " + setting + " with " + renamed + ". Taito gives it to Compose files, " +
					"tasks and the steps that they run as an environment variable; a file that runs " +
					"outside Taito must get the value another way.",
				Guide: guideVariables,
			})
		}
	}

	for _, setting := range slices.Sorted(maps.Keys(commandState)) {
		if slices.Contains(m.settingNames(), setting) {
			continue
		}

		var uses, setters []Use

		for _, use := range m.usage.reads(setting) {
			// A module of Terraform gets its inputs from taito.yaml.
			if !still(use, setting) || m.usage.files[use.File].kind == kindTerraform {
				continue
			}

			if strings.Contains(use.Text, setting+"=") || strings.Contains(use.Text, setting+": ") {
				setters = append(setters, use)
				continue
			}

			uses = append(uses, use)
		}

		if len(uses) == 0 {
			continue
		}

		// A project that sets the value itself, as a CI workflow sets
		// taito_mode=ci, reads its own value where the setting runs; a
		// reader that runs elsewhere, such as the prepare script of
		// package.json, still needs a person to look at it.
		if len(setters) > 0 {
			var places []string

			for _, setter := range setters {
				places = append(places, fmt.Sprintf("%s:%d", setter.File, setter.Line))
			}

			m.checklist.add(ChecklistItem{
				ID:    "state-set:" + setting,
				Kind:  ItemDecide,
				Title: "Check the reads of " + setting + ", which the project sets itself",
				Uses:  uses,
				Why: "the Go version does not set " + setting + " (it was " + commandState[setting] +
					"); the project sets it in " + joinAnd(
					places,
				) + ", so these lines get the value " +
					"only where that runs first",
				Do: "Where a line runs without the setting, such as a script of package.json on " +
					"a CI runner or a test configuration, change it so that it does not read " + setting +
					". Then mark this as done.",
				Guide: guideVariables,
			})

			continue
		}

		m.checklist.add(ChecklistItem{
			ID:    "state:" + setting,
			Kind:  ItemEdit,
			Title: "Replace " + setting + ", which the Go version does not set",
			Uses:  uses,
			Why:   "it was " + commandState[setting],
			Do: "Change each line so that it does not read " + setting + ". The item goes when no " +
				"file reads it, or when a file of the project sets it itself, as in " + setting + "=VALUE.",
			Guide: guideVariables,
		})
	}

	settings := m.settingNames()

	for _, setting := range slices.Sorted(maps.Keys(m.raw)) {
		if slices.Contains(settings, setting) || !LegacyVariable(setting) {
			continue
		}

		for _, use := range m.usage.refers(setting) {
			m.checklist.add(ChecklistItem{
				ID:    fmt.Sprintf("credential:%s:%s", use.File, setting),
				Kind:  ItemEdit,
				Title: "Replace " + setting + " in " + use.File + ", which the migration did not copy",
				Uses:  []Use{use},
				Why: "taito-config.sh sets " + setting + ", but its name or value looks like a " +
					"credential, or its value depends on this computer, so it is not in taito.yaml",
				Do: "Store a credential as a secret and give it to the file with secretRefs or " +
					"secretFiles of a task; set another value under variables. The item goes when the " +
					"file no longer reads " + setting + ".",
				Guide: guideVariables,
			})
		}
	}

	if len(m.usage.prose) > 0 {
		files := map[string]int{}

		for _, use := range m.usage.prose {
			files[use.File]++
		}

		var uses []Use

		for _, use := range m.usage.prose {
			if count := files[use.File]; count > 0 {
				files[use.File] = 0
				use.Text = fmt.Sprintf("%s (%d lines)", use.Text, count)
				uses = append(uses, use)
			}
		}

		m.checklist.add(ChecklistItem{
			ID:    "docs",
			Kind:  ItemDecide,
			Title: "Update the documentation that shows commands of the Bash version",
			Uses:  uses,
			Why:   "documentation is prose, which the migration does not rewrite",
			Do: "Replace taito with " + cliname.Command + " and check each command against the mapping " +
				"table of the guide. Most aliases, such as start, logs:server:dev and db connect:dev, " +
				"stay as they are.",
			Guide: guideDocs,
		})
	}
}

// pluginFates tells what stands for a plugin of the Bash version in the
// Go version. A plugin that is not listed has nothing.
var pluginFates = map[string]string{
	"docker-compose":   "compose",
	"docker":           "images",
	"terraform":        "deployments.terraform",
	"helm":             "deployments.helm",
	"kubectl":          "kubernetes",
	"gcp-run":          "cloudRun",
	"gcp-secrets":      "secrets",
	"aws-secrets":      "secrets",
	"aws-secrets-ssm":  "secrets",
	"azure-secrets":    "secrets",
	"default-secrets":  "secrets",
	"generate-secrets": "secrets",
	"postgres-db":      "databases",
	"mysql-db":         "databases",
	"sqitch-db":        "databases",
	"npm":              "tasks",
	"links-global":     "links",
	"git-global":       "git",
	"gcp":              "the gcloud CLI",
	"aws":              "the aws CLI",
	"azure":            "the az CLI",
	"do":               "the doctl CLI",
	"gcp-global":       "the gcloud CLI",
	"google-global":    "the gcloud CLI",
	"github-ci":        "the CI workflow",
	"gcp-ci":           "the CI workflow",
	"aws-ci":           "the CI workflow",
	"azure-ci":         "the CI workflow",
	"bitbucket-ci":     "the CI workflow",
	"gitlab-ci":        "the CI workflow",
	"ssh":              "compose.host",
	"basic":            "the built-in commands",
	"descriptions":     "the help",
	"autocomplete":     "the completion command",
	"template-global":  "the project templates",
	"run":              "tasks",
}

// checkLeftovers puts on the checklist what the migration leaves behind:
// plugins of the Bash version that nothing stands for, extensions with
// Bash handlers, the user configuration, and the files of the Bash
// version to delete.
func (m *migrator) checkLeftovers() {
	plugins := map[string]bool{}

	for environment, variables := range m.full {
		for _, spec := range strings.Fields(variables["taito_plugins"]) {
			if name, _, _ := strings.Cut(spec, ":"); pluginEnabled([]any{spec}, name, environment) {
				plugins[name] = true
			}
		}
	}

	var gone, extensions []string

	for _, name := range slices.Sorted(maps.Keys(plugins)) {
		switch {
		case m.provided[name] && m.plugins[name] == "":
			extensions = append(extensions, name)
		case m.provided[name] || pluginFates[name] != "":
		default:
			gone = append(gone, name)
		}
	}

	if len(gone) > 0 {
		m.checklist.add(ChecklistItem{
			ID:    "plugins:" + strings.Join(gone, ","),
			Kind:  ItemDecide,
			Title: "Decide what replaces the Bash plugins " + joinAnd(gone),
			Why:   "the Go version has no command for what these plugins did, so the migration writes nothing for them",
			Do: "If the project used their commands, write a task for each, or a version 2 plugin. " +
				"If it did not, mark this as done.",
			Guide: guidePlugins,
		})
	}

	if len(extensions) > 0 {
		m.checklist.add(ChecklistItem{
			ID:    "extensions:" + strings.Join(extensions, ","),
			Kind:  ItemDecide,
			Title: "Convert the Bash extension plugins " + joinAnd(extensions),
			Why:   "the Go version runs only version 2 plugins, which have a manifest",
			Do: "Draft the manifests with '" + cliname.Command + " extension migrate DIRECTORY', " +
				"finish them, and list the plugins under plugins in taito.yaml.",
			Guide: guidePlugins,
		})
	}

	if m.composeWritten {
		m.checklist.add(ChecklistItem{
			ID:    "compose-services",
			Kind:  ItemDecide,
			Title: "Optional: let taito.yaml give the Compose services their secrets and database port",
			Why: "the Compose file repeats secret files and ports that taito.yaml has too; the migration " +
				"leaves it as it is, which keeps working",
			Do: "Run '" + cliname.Command + " compose suggest' to see what compose.services can provide " +
				"instead and which lines of the Compose file it replaces, and add --write to make the " +
				"changes. Or keep the Compose file as it is. Then mark this as done.",
			Guide: guideComposeServices,
		})
	}

	m.checkCI()

	if isFile(filepath.Join(m.directory, LegacyUserConfigName)) {
		m.checklist.add(ChecklistItem{
			ID:    "user-config",
			Kind:  ItemEdit,
			Title: "Move your own settings from " + LegacyUserConfigName + " to " + UserOverridesName,
			Uses:  []Use{{File: LegacyUserConfigName, Line: 1}},
			Why:   "it is your personal file, which Git does not track, so the migration leaves it alone",
			Do: "Write each setting under variables in " + UserOverridesName + ", without the taito_ prefix, " +
				"then delete " + LegacyUserConfigName + ". Every developer of the project does this once.",
			Guide: guideDelete,
		})
	}

	files := m.bashFiles()

	if len(files) > 0 {
		m.checklist.add(ChecklistItem{
			ID:    "delete:bash-configuration",
			Kind:  ItemDelete,
			Title: "Delete the configuration of the Bash version",
			Why: "nothing reads it after the migration, but '" + cliname.Command +
				" config migrate --check' compares the project with it, so it stays until the check passes",
			Do:    "git rm -r " + strings.Join(files, " "),
			Guide: guideDelete,
		})
	}
}

// otherCI are the files of the CI/CD systems whose files the migration
// does not edit.
var otherCI = []string{
	"cloudbuild.yaml", "cloudbuild.yml", ".gitlab-ci.yml", "bitbucket-pipelines.yml",
	"azure-pipelines.yml", "Jenkinsfile", ".circleci/config.yml", "buildspec.yml",
}

// bashWord is the taito command or an image of the Bash version in a
// file of a CI/CD system.
var bashWord = regexp.MustCompile(`taitounited/taito-cli|(?:^|[\s"'\[,])taito(?:[\s"',\]]|$)`)

// variableEnvironment matches a taito command whose environment comes
// from a variable, as in deployment-deploy:${DEPLOY_ENV}.
var variableEnvironment = regexp.MustCompile(
	`\btaito(?:-go)?\b[^#]*:\$(?:\{\{\s*|\{)?[A-Za-z_]`,
)

// checkBranchEnvironments puts on the checklist the CI/CD commands that
// take their environment from a variable. The Bash version read the name
// of a branch as its environment, master and main as prod, and the Go
// version takes only the names of taito.yaml.
func (m *migrator) checkBranchEnvironments() {
	var uses []Use

	for _, file := range slices.Concat(m.usage.paths(kindWorkflow), otherCI) {
		scanned := m.usage.files[file]

		if scanned == nil {
			continue
		}

		for index, line := range scanned.lines {
			if variableEnvironment.MatchString(line) {
				uses = append(uses, Use{File: file, Line: index + 1, Text: strings.TrimSpace(line)})
			}
		}
	}

	for _, use := range m.ciCalls {
		if variableEnvironment.MatchString(use.Text) {
			uses = append(uses, use)
		}
	}

	if len(uses) == 0 {
		return
	}

	m.checklist.add(ChecklistItem{
		ID:    "ci-branch-environment",
		Kind:  ItemDecide,
		Title: "Check the environment that CI/CD passes from a variable",
		Uses:  uses,
		Why: "the Bash version took the name of a Git branch for an environment, and read master " +
			"and main as prod. The Go version takes only the environments of taito.yaml: with " +
			"master it fails with 'environment master is not defined', so a production deployment " +
			"from the master branch would stop",
		Do: "Where the variable holds a branch name, map it to the environment before the command, " +
			"such as with 'case \"${BRANCH}\" in master|main) DEPLOY_ENV=prod ;; *) DEPLOY_ENV=${BRANCH} ;; esac', " +
			"and check the result with '" + cliname.Command + " config explain --env \"${DEPLOY_ENV}\"'.",
		Guide: guideCI,
	})
}

// checkCI puts the CI/CD of the project on the checklist: the workflows
// of GitHub Actions that the migration edited, which only a run can
// check, and the files of other systems, which it does not edit.
// imageRunner matches a line of an action that runs the Taito image with
// docker itself.
var imageRunner = regexp.MustCompile(`taito_image\b.*\}|--entrypoint\b`)

// goRunner matches a line of a workflow that installs the Go version with
// its action or runs its command. The workflow stays on the checklist
// with them, so that the item does not go when the image does: only the
// person who ran the workflow can mark it as done.
var goRunner = regexp.MustCompile(
	`(?i)\buses:\s*TaitoUnited/taito-go@|(?:^|[\s"'\[,;&|(])` + cliname.Command + `(?:[\s"',\]]|$)`,
)

// deployCommand matches a taito command that deploys, in either version.
var deployCommand = regexp.MustCompile(
	`\btaito(?:-go)?\b[^#]*[\s"'](?:deployment-deploy|deployment deploy|deploy)(?:[:\s"']|$)`,
)

// checkUntestedTag puts on the checklist the image tag of the deployments
// of CI/CD. The Terraform and Helm plugins of the Bash version added
// -untested to the tag when they ran in CI with ci_exec_build=true and
// without the file taitoflag_images_exist, so a pipeline that pushes
// TAG-untested and promotes it to TAG after its tests deployed the
// untested image without naming it. The Go version deploys the tag it is
// given.
func (m *migrator) checkUntestedTag() {
	// A sample of a pattern stands for the pattern.
	names := map[string]string{}

	for _, sample := range m.logic.samples {
		names[sample.name] = sample.pattern
		names[sample.check] = sample.pattern
	}

	var environments []string

	for _, environment := range slices.Sorted(maps.Keys(m.full)) {
		variables := m.full[environment]
		name := environment

		if pattern := names[environment]; pattern != "" {
			name = pattern
		}

		if variables["ci_exec_build"] != "true" {
			continue
		}

		for _, spec := range strings.Fields(variables["taito_plugins"]) {
			plugin, _, _ := strings.Cut(spec, ":")

			if (plugin == "terraform" || plugin == "helm") &&
				pluginEnabled([]any{spec}, plugin, environment) {
				if !slices.Contains(environments, name) {
					environments = append(environments, name)
				}

				break
			}
		}
	}

	if len(environments) == 0 {
		return
	}

	var uses []Use

	for _, file := range slices.Concat(m.usage.paths(kindWorkflow), otherCI) {
		scanned := m.usage.files[file]

		if scanned == nil {
			continue
		}

		for index, line := range scanned.lines {
			if deployCommand.MatchString(line) {
				uses = append(uses, Use{File: file, Line: index + 1, Text: strings.TrimSpace(line)})
			}
		}
	}

	m.checklist.add(ChecklistItem{
		ID:    "ci-untested-tag",
		Kind:  ItemDecide,
		Title: "Give the deployments of CI/CD the image tag with -untested themselves",
		Uses:  uses,
		Why: "ci_exec_build is true in " + joinAnd(
			environments,
		) + ". There a deployment of the Bash " +
			"version in CI added -untested to the image tag, unless the tag had it or the file " +
			"taitoflag_images_exist existed, because the build pushes TAG-untested and the pipeline " +
			"promotes it to TAG after the tests. The Go version deploys the tag it is given, so the " +
			"same command would deploy TAG, an image that does not exist yet. '" + cliname.Command +
			" config migrate --check' cannot see this: the tag is a value of the run",
		Do: "Where the pipeline deploys before it promotes the image, pass the tag with the suffix, " +
			"such as '" + cliname.Command + " deploy --env \"${DEPLOY_ENV}\" --image-tag " +
			"\"${IMAGE_TAG}-untested\"', and pass the plain tag where it deploys an image that is " +
			"promoted already. Check each with --plan. If the pipeline never built with the suffix, " +
			"mark this as done.",
		Guide: guideImageTag,
	})
}

func (m *migrator) checkCI() {
	var uses, commands []Use

	for _, file := range m.usage.paths(kindWorkflow) {
		for index, line := range m.usage.files[file].lines {
			// An action of the project that starts the image itself names it
			// through a variable, and often sets the entry point.
			own := !strings.HasPrefix(file, ".github/workflows/") && imageRunner.MatchString(line)
			use := Use{File: file, Line: index + 1, Text: strings.TrimSpace(line)}

			switch {
			case own,
				taitoImage.MatchString(line),
				strings.Contains(line, "taitounited/taito-tools"):
				uses = append(uses, use)
			case goRunner.MatchString(line), bashWord.MatchString(line):
				commands = append(commands, use)
			}
		}
	}

	// Without a line that names an image, the lines that run Taito keep
	// the item: it goes when it is marked as done, not when the image does.
	if len(uses) == 0 {
		uses = commands
	}

	if len(uses) > 0 {
		m.checklist.add(ChecklistItem{
			ID:    "ci-workflow",
			Kind:  ItemDecide,
			Title: "Run the CI/CD workflow once and check it",
			Uses:  uses,
			Why: "the migration replaces the image of the Bash version with the taito-tools image and " +
				"renames the commands, but only a run shows that the workflow works. The taito-tools " +
				"image has " + cliname.Command + " and the tools of its commands, and not Node.js, " +
				"which the images of the Bash version had: a task that runs a package.json script " +
				"needs npm where " + cliname.Command + " runs, and a task with secretFiles cannot " +
				"mount them when " + cliname.Command + " runs in a container and uses the Docker engine " +
				"of the runner. An action of the project that starts the image with docker run is not " +
				"edited",
			Do: "Run each command of the workflow with --plan on your computer, then push a branch " +
				"and watch the run. If a step needs npm or mounts secret files, run " + cliname.Command +
				" on the runner with the GitHub Action (uses: TaitoUnited/taito-go@v" + m.toolsVersion +
				") instead of in the image, with 'tools: container' and the image as 'tools-image': " +
				"the tools of the commands then still run in the image, so that you install no " +
				"Terraform or Cloud SQL proxy on the runner yourself. Mark this as done when the run " +
				"has passed.",
			Guide: guideCI,
		})
	}

	m.checkBranchEnvironments()
	m.checkUntestedTag()
	m.checkCIGates()

	for _, file := range otherCI {
		scanned := m.usage.files[file]

		if scanned == nil {
			continue
		}

		var uses []Use

		for index, line := range scanned.lines {
			if bashWord.MatchString(line) {
				uses = append(uses, Use{File: file, Line: index + 1, Text: strings.TrimSpace(line)})
			}
		}

		if len(uses) > 0 {
			m.checklist.add(ChecklistItem{
				ID:    "ci-file:" + file,
				Kind:  ItemEdit,
				Title: "Update " + file + " for the Go version",
				Uses:  uses,
				Why:   "the migration edits the workflows of GitHub Actions only",
				Do: "Replace the image with ghcr.io/taitounited/taito-tools:VARIANT-" + m.toolsVersion +
					" and the command taito with " + cliname.Command + ", and check each command " +
					"against the mapping table of the guide. The item goes when no line names the " +
					"taito command or an image of the Bash version.",
				Guide: guideCI,
			})
		}
	}
}

// bashFiles are the files and directories of the configuration of the
// Bash version, for git rm: the sourced files and the other files that
// only the Bash version read. A directory stands for its files when the
// migration replaces them all.
func (m *migrator) bashFiles() []string {
	files := map[string]bool{}

	for _, file := range m.usage.bash {
		// The backend settings stay while a module names them.
		if path.Base(file) == "backend.tfvars" && !m.backendsWritten() {
			continue
		}

		files[file] = true
	}

	for _, source := range m.sources {
		if relative, err := filepath.Rel(realPath(m.directory), source); err == nil &&
			filepath.IsLocal(relative) {
			files[filepath.ToSlash(relative)] = true
		}
	}

	if all := slices.Sorted(maps.Keys(files)); slices.ContainsFunc(all, func(file string) bool {
		return strings.HasPrefix(file, "scripts/taito/")
	}) {
		entries, _ := os.ReadDir(filepath.Join(m.directory, "scripts", "taito"))
		whole := len(entries) > 0

		for _, file := range m.listedUnder("scripts/taito/") {
			whole = whole && files[file]
		}

		if whole {
			maps.DeleteFunc(files, func(file string, _ bool) bool {
				return strings.HasPrefix(file, "scripts/taito/")
			})

			files["scripts/taito"] = true
		}
	}

	return slices.Sorted(maps.Keys(files))
}

// listedUnder are the files of the Bash configuration under prefix.
func (m *migrator) listedUnder(prefix string) []string {
	return slices.DeleteFunc(slices.Clone(m.usage.bash), func(file string) bool {
		return !strings.HasPrefix(file, prefix)
	})
}

// backendsWritten tells whether every Terraform module with rendered
// backend settings got its backend in taito.yaml.
func (m *migrator) backendsWritten() bool {
	for _, module := range m.modules {
		if module.backendTemplate == "" {
			return false
		}
	}

	return len(m.modules) > 0
}

// cleanDocument finishes the document of an environment without a legacy
// section: the variables that project files read, kubernetes, images,
// deployments and tasks. leftover are the settings that no typed section
// took, and plugins the plugins of the Bash version.
func (m *migrator) cleanDocument(
	environment string,
	document map[string]any,
	leftover map[string]string,
	plugins []any,
) {
	full := m.full[environment]

	if full == nil {
		full = leftover
	}

	for name := range leftover {
		m.leftover[name] = true
	}

	variables := map[string]any{}

	for setting, name := range m.needed {
		value, set := full[setting]

		switch {
		case setting == "taito_env" && set && value == environment:
			// The environments that run with their own settings share one
			// value, and those that run with the settings of another, such as
			// pr-123 as dev, override it.
			variables[name] = envName
		case set:
			variables[name] = value
		case m.emptyVariables[setting]:
			variables[name] = ""
		}
	}

	if len(variables) > 0 {
		document["variables"] = variables
	}

	m.checkSecrets(environment, full)

	if kubernetes := m.kubernetesSection(environment, full, plugins); kubernetes != nil {
		document["kubernetes"] = kubernetes
	}

	m.proxyTargets(environment, document)
	m.copiedSecrets(environment, full)

	// The container commands of a remote environment need the section of
	// the platform that runs its containers.
	containers := strings.Fields(full["taito_containers"])
	_, kubernetes := document["kubernetes"]
	_, cloudRun := document["cloudRun"]
	_, compose := document["compose"]

	if environment != LocalEnvironment && len(containers) > 0 && !kubernetes && !cloudRun &&
		!compose {
		m.checklist.add(ChecklistItem{
			ID:   "remote-containers",
			Kind: ItemDecide,
			Title: "Add the section of the platform that runs the containers of the remote " +
				"environments",
			Why: "status, logs, shell, exec and restart of a remote environment, as in " +
				cliname.Command + " logs:" + containers[0] + ":" + environment +
				", read a kubernetes or cloudRun section, or compose with a host, and the " +
				"migration found the settings of none: " + environment +
				" has no kubectl, helm or gcp-run plugin and no Compose server",
			Do: "If you use those commands, add the section: for Cloud Run, cloudRun with the " +
				"project, the region and a service for each target. If you do not, mark this as " +
				"done.",
			Guide: guideContainers,
		})
	}

	if images := m.imagesSection(environment, full, plugins); len(images) > 0 {
		document["images"] = images
	}

	if deployments := m.deploymentsSection(environment, full, plugins); len(deployments) > 0 {
		document["deployments"] = deployments
	}

	m.renderedFiles(environment, document)

	if tasks := m.tasksSection(environment, full); len(tasks) > 0 {
		document["tasks"] = tasks
	}

	m.databaseTasks(environment, document)
}

// checkSecrets puts on the checklist the secrets of taito_secrets that the
// migration did not write, because it cannot tell where the Bash version
// kept them: with the kubectl plugin they were Kubernetes secrets, which a
// secrets plugin may have copied from a secret store.
func (m *migrator) checkSecrets(environment string, full map[string]string) {
	var missing []string

	for _, secret := range legacySecrets(environment, full) {
		if m.secretAliases[environment][secret.name] == "" {
			missing = append(missing, secret.name+" ("+cmp.Or(secret.method, "no method")+")")
		}
	}

	if len(missing) == 0 {
		return
	}

	m.checklist.add(ChecklistItem{
		ID:    "secrets:" + environment,
		Kind:  ItemDecide,
		Title: "Add the secrets of " + environment + " under secrets",
		Why: "the migration cannot tell where the Bash version kept " + joinAnd(missing) +
			": it writes the files of the docker-compose plugin in local, the secrets of the " +
			"gcp-secrets, aws-secrets and aws-secrets-ssm plugins, and the Kubernetes secrets of " +
			"the kubectl plugin, but not where a secrets plugin and kubectl both kept them",
		Do: "Write each secret under environments." + environment + ".secrets, or under secrets " +
			"when no other environment has it, with the store that holds its value now (google, " +
			"aws, kubernetes or file) and a generate setting. The kubectl plugin kept NAME.KEY as " +
			"the key KEY of the Kubernetes secret NAME in the namespace of the environment, such as " +
			"kubernetes: {name: NAME, key: KEY}. '" + cliname.Command + " config migrate --check' " +
			"lists the secrets as differences until they are there; then mark this as done.",
		Guide: guideSecrets,
	})
}

// databaseTasks names the tasks that migrate the databases, when the
// project replaced the db commands of the Bash version with scripts of
// package.json, and the SQL file that the Bash version ran in a new
// database.
func (m *migrator) databaseTasks(environment string, document map[string]any) {
	databases, _ := document["databases"].(map[string]any)

	for alias, value := range databases {
		database, ok := value.(map[string]any)

		if !ok {
			continue
		}

		migrate := map[string]any{}

		for _, action := range []string{"deploy", "revert", "rebase", "log", "add", "verify"} {
			if m.tasks["db-"+action] {
				migrate[action] = "db-" + action
			}
		}

		if len(migrate) > 0 {
			database["migrate"] = migrate

			m.noteWith(
				noteDetail{summary: "the tasks that replaced the db commands"},
				NoteMapped,
				"databases."+alias+".migrate",
				"from the package.json scripts that replaced the db commands of the Bash version: "+
					cliname.Command+" database migrate runs the task",
				environment,
			)
		}

		if file := alias + "/db.sql"; isFile(filepath.Join(m.directory, file)) &&
			database["create"] == true {
			database["initFile"] = file
		}
	}
}

// kubernetesSection writes the kubernetes section of an environment that
// the kubectl or helm plugin applies to. The namespace is taito_namespace.
// The context is the one that gcloud names for a GKE cluster; for another
// cluster it is a guess that goes on the checklist. Targets need label
// selectors, which the Bash version did not have: it found the pods by
// their names.
func (m *migrator) kubernetesSection(
	environment string,
	full map[string]string,
	plugins []any,
) section {
	namespace := full["taito_namespace"]

	if !pluginEnabled(plugins, "kubectl", environment) &&
		!pluginEnabled(plugins, "helm", environment) ||
		!validDNSLabel(namespace, 63) {
		return nil
	}

	m.consumed["taito_namespace"] = true
	cluster, name := full["kubernetes_cluster"], full["kubernetes_name"]
	// kubernetes_cluster is the context, which full-stack-template sets to
	// ${kubernetes_cluster_prefix}${kubernetes_name}; a cluster that ends
	// in _ is the prefix alone.
	context := cluster

	if strings.HasSuffix(cluster, "_") {
		context = cluster + name
	}

	if !strings.HasPrefix(cluster, "gke_") || name == "" {
		context = cmp.Or(name, namespace)

		m.checklist.add(ChecklistItem{
			ID:    "kubernetes-context",
			Kind:  ItemDecide,
			Title: "Set kubernetes.context to the kube context of each environment",
			Why: "the Bash version made its own kube context in its container, so " +
				"taito-config.sh does not name the context of your kubeconfig; the migration wrote " +
				context + " for " + environment,
			Do: "Run 'kubectl config get-contexts' and write the name under kubernetes.context " +
				"of the base settings or of the environment.",
			Guide: guideKubernetes,
		})
	}

	for _, setting := range []string{"kubernetes_cluster", "kubernetes_name", "kubernetes_user"} {
		m.consumed[setting] = true
	}

	if targets := strings.Fields(full["taito_containers"]); len(targets) > 0 {
		m.checklist.add(ChecklistItem{
			ID:    "kubernetes-targets",
			Kind:  ItemDecide,
			Title: "Add kubernetes.targets with the label selector of each target",
			Why: "the Bash version found the pods of a target by their names; the Go version selects " +
				"them by labels, which taito-config.sh does not have",
			Do: "Run 'kubectl get pods --show-labels -n " + namespace + "' and write, for each of " +
				joinAnd(
					targets,
				) + ", kubernetes.targets.NAME.selector, such as app=" + namespace + "-server.",
			Guide: guideKubernetes,
		})
	}

	m.note(
		NoteMapped,
		"kubernetes",
		"from taito_namespace, kubernetes_cluster and kubernetes_name",
		environment,
	)

	return section{"context": context, "namespace": namespace}
}

var (
	bakeTarget   = regexp.MustCompile(`(?m)^\s*target\s+"([A-Za-z0-9_-]+)"`)
	bakeVariable = regexp.MustCompile(`(?m)^\s*variable\s+"([A-Za-z0-9_]+)"`)
)

// bakeFileName is the Bake file that the images of a migrated project
// build from.
const bakeFileName = "docker-bake.hcl"

// imagesSection writes an image for each container of taito_containers
// that the Bake file of the project has a target for. The Bash version
// built TARGET/Dockerfile.build itself; a project without a Bake file gets
// a checklist item with the file to write.
func (m *migrator) imagesSection(
	environment string,
	full map[string]string,
	plugins []any,
) map[string]any {
	data, err := os.ReadFile(filepath.Join(m.directory, bakeFileName))
	containers := slices.DeleteFunc(
		strings.Fields(full["taito_containers"]),
		func(container string) bool {
			return !ValidName(container) ||
				!isFile(filepath.Join(m.directory, container, "Dockerfile.build")) &&
					!isFile(filepath.Join(m.directory, container, "Dockerfile"))
		},
	)

	remote := pluginEnabled(plugins, "docker", environment) && environment != LocalEnvironment
	prepared := m.preparedImages()
	targets, tag := map[string]bool{}, ""

	for _, match := range bakeTarget.FindAllStringSubmatch(string(data), -1) {
		targets[match[1]] = true
	}

	// The images that the Bash version built from another directory or
	// with another Dockerfile, and that the Bake file does not build.
	var others, lines []string

	var uses []Use

	for _, image := range prepared {
		if targets[image.target] {
			continue
		}

		uses = append(uses, image.use)

		if line := image.bakeTargetText(); !slices.Contains(lines, line) {
			lines = append(lines, line)
			others = append(others, image.target)
		}
	}

	builds := ""

	if len(lines) > 0 {
		builds = " The lines below built " + joinAnd(others) + " from another directory or with " +
			"another Dockerfile, as artifact prepare:TARGET:ENV TAG DOCKERTARGET SAVE CONTEXT " +
			"SERVICE_DIR DOCKERFILE told the docker plugin; their Bake targets: " +
			strings.Join(lines, "; ") + "."
	}

	if err != nil {
		names := slices.Compact(slices.Sorted(slices.Values(append(slices.Clone(containers),
			others...))))

		if remote && len(names) > 0 {
			m.checklist.add(ChecklistItem{
				ID:    "images",
				Kind:  ItemDecide,
				Title: "Write " + bakeFileName + " and the images section for " + joinAnd(names),
				Uses:  uses,
				Why: "the Bash version built each directory with its Dockerfile.build and pushed the image " +
					"to taito_container_registry itself; the Go version builds the targets of a Bake file, " +
					"which the project does not have",
				Do: "Copy the Bake file of the guide, with a target for each container, and add " +
					"images.NAME with bakeFile, bakeTarget and imageTagVariable." + builds + " Skip " +
					"this if the CI workflow builds the images without Taito.",
				Guide: guideImages,
			})
		}

		return nil
	}

	if remote && len(lines) > 0 {
		m.checklist.add(ChecklistItem{
			ID:    "images",
			Kind:  ItemDecide,
			Title: "Add the targets of " + joinAnd(others) + " to " + bakeFileName,
			Uses:  uses,
			Why: "the Bash version built these images itself, and " + bakeFileName + " has no " +
				"target for them",
			Do: "Add the targets to " + bakeFileName + " and images.NAME with bakeFile, bakeTarget " +
				"and imageTagVariable to taito.yaml." + builds,
			Guide: guideImages,
		})
	}

	for _, match := range bakeVariable.FindAllStringSubmatch(string(data), -1) {
		if slices.Contains([]string{"IMAGE_TAG", "TAG", "taito_build_image_tag"}, match[1]) &&
			tag == "" {
			tag = match[1]
		}
	}

	images := map[string]any{}

	for _, container := range containers {
		if !targets[container] {
			continue
		}

		image := map[string]any{"bakeFile": bakeFileName, "bakeTarget": container}

		if tag != "" {
			image["imageTagVariable"] = tag
		}

		images[container] = image
	}

	if len(images) > 0 {
		m.note(
			NoteMapped,
			"images",
			"the targets of "+bakeFileName+" that are named like the containers of taito_containers",
			environment,
		)
	}

	return images
}

// terraformModuleFiles is what the migration reads of a Terraform module
// in scripts/terraform.
type terraformModuleFiles struct {
	name, directory string
	// variables are the input variables that the module declares.
	variables []string
	// merged tells that the module reads the merged values file that the
	// Bash version rendered.
	merged bool
	// backendTemplate is the file with the backend settings that the Bash
	// version rendered for the module, relative to the project.
	backendTemplate string
	// importState tells that the module has an import_state script.
	importState bool
}

var terraformVariable = regexp.MustCompile(`(?m)^\s*variable\s+"([A-Za-z_][A-Za-z0-9_]*)"`)

// mergedValues is the file that the Bash version rendered from
// scripts/terraform.yaml and scripts/terraform-ENV.yaml.
const mergedValues = "scripts/terraform-merged.json.tmp"

// terraformModules reads the modules of scripts/terraform, by name.
func terraformModules(directory string) map[string]terraformModuleFiles {
	root := filepath.Join(directory, "scripts", "terraform")
	entries, _ := os.ReadDir(root)
	modules := map[string]terraformModuleFiles{}

	for _, entry := range entries {
		if !entry.IsDir() || !ValidName(entry.Name()) ||
			!hasTerraformFiles(filepath.Join(root, entry.Name())) {
			continue
		}

		module := terraformModuleFiles{
			name:      entry.Name(),
			directory: "scripts/terraform/" + entry.Name(),
		}
		files, _ := filepath.Glob(filepath.Join(root, entry.Name(), "*.tf"))

		for _, file := range files {
			data, err := os.ReadFile(file)

			if err != nil {
				continue
			}

			for _, match := range terraformVariable.FindAllStringSubmatch(string(data), -1) {
				module.variables = append(module.variables, match[1])
			}

			module.merged = module.merged ||
				strings.Contains(string(data), "terraform-merged.json.tmp")
		}

		slices.Sort(module.variables)
		module.variables = slices.Compact(module.variables)
		module.importState = isFile(filepath.Join(root, entry.Name(), "import_state"))
		modules[module.name] = module
	}

	// The backend settings: the template of the module, or that of the
	// provider module, as the Bash version looked for them.
	for name, module := range modules {
		if isFile(filepath.Join(root, name, "templates", "backend.tfvars")) {
			module.backendTemplate = module.directory + "/templates/backend.tfvars"
			modules[name] = module
		}
	}

	return modules
}

var backendLine = regexp.MustCompile(`^\s*([A-Za-z_][A-Za-z0-9_]*)\s*=\s*"(.*)"\s*$`)

// backend renders the backend settings of a module from its template
// with the settings of an environment, as the Bash version did, or
// returns nil when the module has no template or a setting of the
// template has no value.
func (m *migrator) backend(module terraformModuleFiles, full map[string]string) map[string]any {
	template := module.backendTemplate
	provider := full["taito_provider"]

	if template == "" && provider != "" && provider != module.name {
		// The template of the provider module, with its name replaced.
		shared := "scripts/terraform/" + provider + "/templates/backend.tfvars"

		if isFile(filepath.Join(m.directory, filepath.FromSlash(shared))) {
			template = shared
		}
	}

	if template == "" {
		return nil
	}

	data, err := os.ReadFile(filepath.Join(m.directory, filepath.FromSlash(template)))

	if err != nil {
		return nil
	}

	text := string(data)

	if template != module.backendTemplate {
		text = strings.Replace(text, provider, module.name, 1)
	}

	settings := map[string]any{}

	for line := range strings.Lines(text) {
		if trimmed := strings.TrimSpace(line); trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}

		match := backendLine.FindStringSubmatch(strings.TrimRight(line, "\r\n"))

		if match == nil {
			return nil
		}

		value, complete := expand(match[2], full)

		if !complete {
			return nil
		}

		for _, name := range simpleReference.FindAllString(match[2], -1) {
			m.consumed[strings.Trim(name, "${}")] = true
		}

		settings[match[1]] = value
	}

	if len(settings) == 0 {
		return nil
	}

	return settings
}

// imageTagVariables are the input variables that the Bash version set to
// the image tag of a deployment.
var imageTagVariables = []string{"taito_build_image_tag", "taito_target_image"}

// moduleSection writes a module of deployments.terraform: the directory,
// the backend, the input variables that the Bash version passed as
// TF_VAR_ variables, the image tag variable and the values file.
func (m *migrator) moduleSection(
	module terraformModuleFiles,
	full map[string]string,
) map[string]any {
	settings := map[string]any{"directory": module.directory}

	if backend := m.backend(module, full); backend != nil {
		settings["backend"] = backend
	} else {
		settings["state"] = module.directory + "/" + envName + "/terraform.tfstate"

		m.checklist.add(ChecklistItem{
			ID:    "terraform-backend:" + module.name,
			Kind:  ItemDecide,
			Title: "Check the Terraform state of the module " + module.name,
			Why: "the module has no templates/backend.tfvars that the migration could read, so it wrote " +
				"the local state file that the Bash version used without one, " + module.directory +
				"/ENV/terraform.tfstate",
			Do: "If the module has a remote backend, write its settings under deployments.terraform." +
				module.name + ".backend and remove state.",
			Guide: guideTerraform,
		})
	}

	passed := bashTerraformVariables(
		full,
		filepath.Join(m.directory, filepath.FromSlash(module.directory)),
	)
	variables := map[string]any{}

	for _, variable := range module.variables {
		value, set := passed[variable]

		switch name := m.needed[variable]; {
		case slices.Contains(imageTagVariables, variable):
			if settings["imageTagVariable"] == nil {
				settings["imageTagVariable"] = variable
			}
		case !set && commandState[variable] != "":
			m.checklist.add(ChecklistItem{
				ID:    "terraform-input:" + module.name + ":" + variable,
				Kind:  ItemDecide,
				Title: "Set the input variable " + variable + " of the Terraform module " + module.name,
				Uses:  m.usage.reads(variable),
				Why: "the Bash version passed it to the module while a command ran, and the Go version " +
					"does not: it was " + commandState[variable],
				Do: "Add it under deployments.terraform." + module.name + ".variables in taito.yaml, " +
					"with another value under each environment that needs one. The item goes when " +
					"every environment with the module sets it; mark it as done if you give the " +
					"variable a default in the module instead.",
				Guide: guideTerraform,
			})
		case !set || m.arrives(variable):
		case strings.HasPrefix(value, "[") && !strings.HasPrefix(full[variable], "["):
			// A list that the Bash version made of the words of a setting.
			variables[variable] = terraformList(value)
			m.consumed[variable] = true
		case name != "":
			variables[variable] = valuePrefix + name + "}"
		default:
			variables[variable] = value
			m.consumed[variable] = true
		}
	}

	if len(variables) > 0 {
		settings["variables"] = variables
	}

	if module.merged && isFile(filepath.Join(m.directory, "scripts", "terraform.yaml")) {
		settings["render"] = map[string]any{
			"files":  []any{"scripts/terraform.yaml", "scripts/terraform-" + envName + ".yaml"},
			"output": mergedValues,
		}
	}

	if module.importState {
		settings["importState"] = true
	}

	return settings
}

// deploymentsSection writes the Terraform modules and the Helm release of
// an environment, with the workflows that the commands of the Bash
// version ran: env apply applied the provider, auth, env-*, target and
// uptime modules; deployment deploy the PROVIDER-deploy and deploy-*
// modules and the Helm release; down destroyed the deployment; and env
// destroy all of them, in reverse.
func (m *migrator) deploymentsSection(
	environment string,
	full map[string]string,
	plugins []any,
) map[string]any {
	terraform := map[string]any{}
	workflows := map[string][]any{}
	step := func(workflow, kind, name, action string) {
		entry := map[string]any{kind: name}

		if action != "" {
			entry["action"] = action
		}

		workflows[workflow] = append(workflows[workflow], entry)
	}

	if pluginEnabled(plugins, "terraform", environment) {
		for _, name := range slices.Sorted(maps.Keys(m.modules)) {
			terraform[name] = m.moduleSection(m.modules[name], full)
		}

		provider := full["taito_provider"]
		exists := func(name string) bool { _, found := m.modules[name]; return found && name != "" }
		prefixed := func(prefix string) []string {
			return slices.DeleteFunc(slices.Sorted(maps.Keys(m.modules)), func(name string) bool {
				return !strings.HasPrefix(name, prefix+"-")
			})
		}

		var apply, deploy []string

		if exists(provider) {
			apply = append(apply, provider)
		}

		if auth := full["taito_auth_provider"]; auth != "" && exists(auth+"-auth") {
			apply = append(apply, auth+"-auth")
		}

		apply = append(apply, prefixed("env")...)

		if uptime := full["taito_uptime_provider"]; uptime != "" && exists(uptime+"-uptime") {
			apply = append(apply, uptime+"-uptime")
		}

		platforms := strings.Fields(full["taito_deployment_platforms"])

		if deployment := provider + "-deploy"; exists(deployment) &&
			(len(platforms) == 0 || slices.Contains(platforms, "terraform")) {
			deploy = append(deploy, deployment)
			step("down", "terraform", deployment, "destroy")
		}

		deploy = append(deploy, prefixed("deploy")...)

		for _, name := range apply {
			step("apply", "terraform", name, "")
		}

		for _, name := range deploy {
			step("deploy", "terraform", name, "")
			step("destroy", "terraform", name, "destroy")
		}

		for index := len(apply) - 1; index >= 0; index-- {
			step("destroy", "terraform", apply[index], "destroy")
		}

		var unused []string

		for _, name := range slices.Sorted(maps.Keys(m.modules)) {
			if !slices.Contains(apply, name) && !slices.Contains(deploy, name) {
				unused = append(unused, name)
			}
		}

		if len(unused) > 0 {
			m.checklist.add(ChecklistItem{
				ID:   "terraform-modules:" + strings.Join(unused, ","),
				Kind: ItemDecide,
				Title: "Add the Terraform modules " + joinAnd(
					unused,
				) + " to a workflow, or leave them out",
				Why: "the commands of the Bash version ran modules by their names (PROVIDER, PROVIDER-auth, " +
					"env-*, PROVIDER-deploy, deploy-*, PROVIDER-uptime), and these have other names, so the " +
					"migration wrote them under deployments.terraform without a workflow step",
				Do: "Add a step to deployments.workflows for each module that an environment needs. " +
					"'" + cliname.Command + " terraform module apply NAME --env ENV' runs one by name.",
				Guide: guideTerraform,
			})
		}

		for _, setting := range []string{
			"taito_provider", "taito_auth_provider", "taito_uptime_provider", "taito_deployment_platforms",
		} {
			m.consumed[setting] = true
		}

		if len(terraform) > 0 {
			m.note(
				NoteMapped,
				"deployments.terraform",
				"the modules of scripts/terraform, with the backend, the input variables and the values "+
					"file that the terraform plugin gave them",
				environment,
			)
		}
	}

	helm := map[string]any{}

	if m.helmRelease(environment, full) {
		release := map[string]any{
			"name":          full["taito_project"] + "-" + envName,
			"chart":         helmChart,
			"install":       true,
			"imageTagValue": m.imageTagPaths(),
		}

		var files []any

		// The files of the settings environment, as the plugin read them,
		// and then what it set with --set.
		if isFile(filepath.Join(m.directory, "scripts", "helm.yaml")) {
			files = append(
				files,
				"scripts/helm.yaml",
				"scripts/helm-"+m.settingsEnvironment()+".yaml",
			)
		}

		if m.helmSet {
			files = append(files, HelmSetFile)
		}

		if len(files) > 0 {
			release["render"] = map[string]any{"files": files}
		}

		helm["app"] = release

		step("deploy", "helm", "app", "")
		step("down", "helm", "app", "uninstall")
		// The release goes before the modules that it runs on.
		workflows["destroy"] = append(
			[]any{map[string]any{"helm": "app", "action": "uninstall"}},
			workflows["destroy"]...)

		m.note(
			NoteMapped,
			"deployments.helm",
			"the chart of scripts/helm as the release PROJECT-ENV, with the values of scripts/helm.yaml "+
				"and scripts/helm-ENV.yaml, as the helm plugin deployed it",
			environment,
		)
		m.checklist.add(ChecklistItem{
			ID:    "helm-values",
			Kind:  ItemDecide,
			Title: "Check the values of the Helm release with a plan",
			Why: "the helm plugin of the Bash version also set build.version, build.commit and the " +
				"values of its templates from the settings, which the migration cannot see in the chart",
			Do: "Run '" + cliname.Command + " deploy --env ENV --image-tag TAG --plan' and compare the " +
				"values with a release of the Bash version ('helm get values RELEASE').",
			Guide: guideKubernetes,
		})
	}

	deployments := map[string]any{}

	if len(terraform) > 0 {
		deployments["terraform"] = terraform
	}

	if len(helm) > 0 {
		deployments["helm"] = helm
	}

	lifecycle := map[string]any{}

	for name, steps := range workflows {
		if len(steps) == 0 {
			continue
		}

		if deployments["workflows"] == nil {
			deployments["workflows"] = map[string]any{}
		}

		deployments["workflows"].(map[string]any)[name] = steps

		if name != "deploy" {
			lifecycle[name] = name
		}
	}

	if len(lifecycle) > 0 {
		deployments["lifecycle"] = lifecycle
	}

	return deployments
}

// sectionSettings are the settings that the sections of taito.yaml stand
// for although no section takes them as they are: the secrets and their
// stores, the containers of the images and the Compose targets, and the
// namespace in the names of the secrets.
var sectionSettings = []string{
	"taito_secrets", "taito_remote_secrets", "taito_local_secrets", "taito_cicd_secrets",
	"taito_testing_secrets", "taito_secret_hints", "taito_provider_secrets_location",
	"taito_containers", "taito_targets", "taito_namespace",
}

// noteClean adds the notes of a migration without a legacy section that
// are about all environments, and returns the settings that it drops.
func (m *migrator) droppedSettings() []string {
	dropped := map[string]bool{}

	for name := range m.leftover {
		if m.needed[name] == "" && !m.consumed[name] && m.names.to[name] == "" &&
			!slices.Contains(configSettings, name) && !slices.Contains(sectionSettings, name) {
			dropped[name] = true
		}
	}

	return slices.Sorted(maps.Keys(dropped))
}
