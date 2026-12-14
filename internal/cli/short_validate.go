package cli

import (
	"fmt"

	"github.com/TaitoUnited/taito-go/internal/project"
)

// addressProblems lists the targets that are named like an environment of
// the project, or that an environment pattern matches: the address of a
// short form, such as restart:dev, would name both. config validate
// refuses them, so that an address never has two readings.
func addressProblems(file project.File) []error {
	var problems []error

	seen := map[string]bool{}

	check := func(prefix, section, kind, example string, names []string) {
		for _, name := range names {
			// local is every project's, and names no environment in an
			// address that a target of that name would not.
			if name == project.LocalEnvironment || !file.Defines(name) || seen[section+"."+name] {
				continue
			}

			seen[section+"."+name] = true
			clash := "is named like the environment " + name

			if pattern := file.PatternOf(name); pattern != "" {
				clash = "matches the environment pattern " + pattern
			}

			problems = append(problems, fmt.Errorf(
				"%s: %s%s.%s: the %s %s, so that the short form %s %s:%s has two readings; rename one of them",
				file.Path,
				prefix,
				section,
				name,
				kind,
				clash,
				rootName,
				example,
				name,
			))
		}
	}

	checkAll := func(prefix string, config project.Effective) {
		check(prefix, "compose.targets", "target", "restart", composeTargets(config))
		check(prefix, "kubernetes.targets", "target", "restart", kubernetesTargets(config))
		check(prefix, "cloudRun.targets", "target", "restart", cloudRunTargets(config))
		check(prefix, "databases", "database", "db connect", databaseTargets(config))
	}

	if base, err := file.Resolve(""); err == nil {
		checkAll("", base)
	}

	for _, sample := range file.Samples("") {
		if config, err := file.Resolve(sample.Name); err == nil {
			checkAll("environments."+sample.Entry+".", config)
		}
	}

	return problems
}

// addressWarnings lists the pairs of tasks that an address cannot tell
// apart: NAME in the environment ENV, and NAME-ENV.
func addressWarnings(file project.File) []string {
	base, err := file.Resolve("")

	if err != nil {
		return nil
	}

	var warnings []string

	for _, task := range taskTargets(base) {
		for index := range len(task) {
			name, suffix := task[:index], task[index+1:]

			if _, defined := base.Tasks[name]; task[index] != '-' || !defined ||
				!file.Defines(suffix) {
				continue
			}

			warnings = append(warnings, fmt.Sprintf(
				"tasks %s and %s: %s %s:%s has two readings, %s in the environment %s and %s, and is refused; "+
					"run them with %s task run",
				name,
				task,
				rootName,
				name,
				suffix,
				name,
				suffix,
				task,
				rootName,
			))
		}
	}

	return warnings
}
