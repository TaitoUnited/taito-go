package project

import (
	"maps"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/cliname"
	"github.com/TaitoUnited/taito-go/internal/shortform"
)

// ciGate is a ci_exec_* setting of the Bash version, which turned a step of
// its CI/CD on or off for an environment while taito_mode was ci. The Go
// version has no such settings: the workflow decides what runs.
type ciGate struct {
	setting string
	// what describes the steps, and keys are the commands that they ran.
	what string
	keys []string
	// ran tells whether the step ran with a value of the setting.
	ran func(value string) bool
}

// ciGates are the settings that the plugins of the Bash version read: the
// docker, npm and basic plugins ran the test suites and deployment verify
// only with ci_exec_test=true, the helm plugin skipped the deployment with
// ci_exec_deploy=false, and the semantic-release plugin ran build prepare
// and build release only with ci_exec_release=true. ci_exec_test_init ran
// init --clean before each suite, and ci_exec_revert reverted a deployment
// whose verify failed.
var ciGates = []ciGate{
	{
		setting: "ci_exec_test",
		what:    "the test suites and deployment verify",
		keys:    []string{"test", "util-test", "deployment-verify", "test-env"},
		ran:     func(value string) bool { return value == "true" },
	},
	{
		setting: "ci_exec_deploy",
		what:    "the deployment",
		keys:    []string{"deployment-deploy", "deploy"},
		ran:     func(value string) bool { return value != "false" },
	},
	{
		setting: "ci_exec_release",
		what:    "the release of semantic-release (build prepare and build release)",
		keys:    []string{"build-prepare", "build-release", "artifact-release"},
		ran:     func(value string) bool { return value == "true" },
	},
	{
		setting: "ci_exec_test_init",
		what:    "init --clean before each test suite",
		ran:     func(value string) bool { return value == "true" },
	},
	{
		setting: "ci_exec_revert",
		what:    "the revert of a deployment whose verify failed",
		ran:     func(value string) bool { return value == "true" },
	},
}

// ciCommands are the taito commands of the CI workflows of GitHub
// Actions, as the Bash version wrote them, by line: those of run steps and
// those of docker steps, whose arguments are the command.
func (m *migrator) ciCommands() map[Use]string {
	commands := map[Use]string{}

	for _, file := range m.usage.paths(kindWorkflow) {
		scanned := m.usage.files[file]
		trimmed := make([]string, len(scanned.lines))

		for index, line := range scanned.lines {
			trimmed[index] = strings.TrimRight(line, "\r\n")

			if scanned.comment[index] {
				continue
			}

			for _, found := range m.calls(trimmed[index]) {
				use := Use{File: file, Line: index + 1, Text: strings.TrimSpace(trimmed[index])}
				commands[use] = shortform.Key(found.words)
			}
		}

		for _, step := range dockerSteps(trimmed) {
			if step.args == "" {
				continue
			}

			for _, found := range m.calls("taito " + step.args) {
				use := Use{File: file, Line: step.uses + 1, Text: "args: " + step.args}
				commands[use] = shortform.Key(found.words)
			}
		}
	}

	return commands
}

// checkCIGates puts on the checklist each ci_exec_* setting that turned a
// step off in some environments: the Go version runs what the workflow
// runs in every environment, so the test suites, for one, would run in
// production too.
func (m *migrator) checkCIGates() {
	commands := m.ciCommands()

	for _, gate := range ciGates {
		var ran, skipped []string

		for _, environment := range slices.Sorted(maps.Keys(m.full)) {
			if environment == LocalEnvironment {
				continue
			}

			name := m.shownName(environment)

			list := &skipped

			if gate.ran(m.full[environment][gate.setting]) {
				list = &ran
			}

			if !slices.Contains(*list, name) {
				*list = append(*list, name)
			}
		}

		var uses []Use

		for use, key := range commands {
			if slices.Contains(gate.keys, key) {
				uses = append(uses, use)
			}
		}

		sortUses(uses)

		item := ChecklistItem{
			ID:    "ci-gate:" + gate.setting,
			Kind:  ItemDecide,
			Uses:  uses,
			Guide: guideCI,
		}

		switch {
		case len(gate.keys) == 0 && len(ran) > 0:
			// A step that the Go version does not take at all.
			item.Title = "Decide whether CI/CD needs " + gate.what
			item.Why = "in CI/CD the Bash version did " + gate.what + " in " + joinAnd(ran) +
				", as " + gate.setting + " was true there. The Go version has no such setting and " +
				"does not do it"
			item.Do = "If those environments need it, add a step to the workflow that does it, such " +
				"as '" + cliname.Command + " db recreate:ENV --yes' before the tests. Then mark this " +
				"as done."
		case len(gate.keys) == 0, len(skipped) == 0, len(uses) == 0:
			continue
		default:
			item.Title = "Run " + gate.what + " in CI/CD only where " + gate.setting + " ran them"
			item.Why = "in CI/CD the Bash version read " + gate.setting + " for " + gate.what +
				", which ran in " + joinAnd(ran) + " and not in " + joinAnd(skipped) + ". The Go " +
				"version has no such setting and the migration drops it: a step of the workflow " +
				"runs in every environment whose branch runs the workflow"
			item.Do = "Give each step a condition that runs it only in those environments, such as " +
				"'if: " + ciCondition(
				ran,
			) + "' with the variable that holds the environment. Then " +
				"mark this as done."

			if len(ran) == 0 {
				item.Title = "Decide whether CI/CD runs " + gate.what
				item.Why = "in CI/CD the Bash version ran " + gate.what + " only with " +
					gate.setting + "=true, which no environment set, so these steps did nothing. " +
					"The Go version has no such setting and the migration drops it: the steps now " +
					"run in every environment whose branch runs the workflow"
				item.Do = "Remove the steps, or keep them where they should run now, with a " +
					"condition such as 'if: env.ENV == 'dev'' with the variable that holds the " +
					"environment. Then mark this as done."
			}
		}

		m.checklist.add(item)
	}
}

// shownName is the name of an environment on the checklist: the pattern
// for a sample of one.
func (m *migrator) shownName(environment string) string {
	for _, sample := range m.logic.samples {
		if environment == sample.name || environment == sample.check {
			return sample.pattern
		}
	}

	return environment
}

// checkCredentials asks each person and the CI workflow to fetch the
// credentials of each GKE cluster once, with the command that gives the
// context of taito.yaml, as the Bash version fetched them in its container
// on every run. Environments may be in different clusters and projects,
// such as prod.
func (m *migrator) checkCredentials() {
	byContext := map[string][]string{}

	for environment, full := range m.full {
		plugins := pluginList(full)
		cluster, name := full["kubernetes_cluster"], full["kubernetes_name"]

		if environment == LocalEnvironment || !pluginEnabled(plugins, "kubectl", environment) &&
			!pluginEnabled(plugins, "helm", environment) ||
			!validDNSLabel(full["taito_namespace"], 63) ||
			!strings.HasPrefix(cluster, "gke_") || name == "" {
			continue
		}

		// As kubernetesSection writes the context.
		context := cluster

		if strings.HasSuffix(cluster, "_") {
			context = cluster + name
		}

		name = m.shownName(environment)

		if !slices.Contains(byContext[context], name) {
			byContext[context] = append(byContext[context], name)
		}
	}

	if len(byContext) == 0 {
		return
	}

	var commands, contexts []string

	for _, context := range slices.Sorted(maps.Keys(byContext)) {
		environments := byContext[context]
		slices.Sort(environments)
		contexts = append(contexts, context+" for "+joinAnd(environments))
		commands = append(commands, "'"+gkeCredentials(context)+"' ("+joinAnd(environments)+")")
	}

	m.checklist.add(ChecklistItem{
		ID:    "kubernetes-credentials",
		Kind:  ItemDecide,
		Title: "Get the credentials of the clusters once on each computer",
		Why: "kubernetes.context is the context that gcloud names (" + strings.Join(
			contexts,
			"; ",
		) +
			"); the Bash version fetched the credentials in its container on every run",
		Do: "Run " + joinAnd(commands) + " once on each computer, and in the CI workflow before " +
			"the commands of the environment, such as with the get-gke-credentials action. Then " +
			"mark this as done.",
		Guide: guideKubernetes,
	})
}

// gkeCredentials is the gcloud command that writes the kube context
// gke_PROJECT_LOCATION_CLUSTER: a location with a zone letter, such as
// europe-west1-b, is a zone, and one without, such as europe-west1, a
// region.
func gkeCredentials(context string) string {
	parts := strings.SplitN(strings.TrimPrefix(context, "gke_"), "_", 3)

	if len(parts) < 3 {
		return "gcloud container clusters get-credentials CLUSTER --project PROJECT --region REGION"
	}

	location := "--region " + parts[1]

	if strings.Count(parts[1], "-") >= 2 {
		location = "--zone " + parts[1]
	}

	return "gcloud container clusters get-credentials " + parts[2] + " --project " + parts[0] +
		" " + location
}

// ciCondition is an example condition of GitHub Actions that is true in
// the environments, patterns included.
func ciCondition(environments []string) string {
	if len(environments) == 0 {
		return "false"
	}

	var tests []string

	for _, name := range environments {
		if prefix, pattern := strings.CutSuffix(name, "*"); pattern {
			tests = append(tests, "startsWith(env.ENV, '"+prefix+"')")
		} else {
			tests = append(tests, "env.ENV == '"+name+"'")
		}
	}

	return strings.Join(tests, " || ")
}

// sortUses sorts uses by file and line.
func sortUses(uses []Use) {
	slices.SortFunc(uses, func(a, b Use) int {
		if a.File != b.File {
			return strings.Compare(a.File, b.File)
		}

		return a.Line - b.Line
	})
}
