package project

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// The migration evaluates taito-config.sh only for the environments of
// taito_environments and local, so the logic that configures other
// environments by their name, such as pr-123 or f-login, is lost. These
// heuristics find the common forms of that logic in 1.x projects:
//
//   - environmentFile: an env-NAME.sh file next to a sourced file, which no
//     migrated environment sourced and whose NAME is not an environment of
//     taito_environments, such as scripts/taito/env-pr.sh;
//   - environmentTest: a test of taito_env or taito_target_env against a
//     glob with a literal prefix in a sourced file, such as
//     [[ ${taito_target_env} == "pr-"* ]];
//   - caseLabel: a case label with a literal prefix, such as f-*), in a
//     sourced file that has a case statement on taito_env or
//     taito_target_env (the label may belong to another case statement of
//     the same file).
//
// They miss logic written in other ways, such as a regular expression
// match, and they may report a test that only picks a value. Either way
// the report asks for a review.
var (
	environmentFile = regexp.MustCompile(`^env-([A-Za-z0-9_-]+)\.sh$`)
	environmentTest = regexp.MustCompile(`\$\{?(?:taito_target_env|taito_env)\}?"?\s*(?:==?|!=)\s*"?([A-Za-z0-9][A-Za-z0-9_-]*)"?\*`)
	environmentCase = regexp.MustCompile(`\bcase\s+"?\$\{?(?:taito_target_env|taito_env)\}?"?\s+in\b`)
	caseLabel       = regexp.MustCompile(`(?m)^\s*\(?"?([A-Za-z0-9][A-Za-z0-9_-]*)"?\*\s*\)`)
)

// maxSamples limits the environments that are evaluated as samples of the
// patterns.
const maxSamples = 3

// environmentLogic is what the configuration does for environments that
// the migration does not evaluate.
type environmentLogic struct {
	// files are the env-NAME.sh files that no migrated environment sourced,
	// relative to the project directory.
	files []string
	// tests are the patterns of the environment names that each sourced
	// file tests, by the file relative to the project directory.
	tests map[string][]string
	// samples are the environments evaluated for the patterns.
	samples []environmentSample
}

// environmentSample is an environment evaluated as an example of a
// pattern, and the settings in which it differs from the base environment.
type environmentSample struct {
	name, pattern, base string
	differs             []string
	problem             error
}

func (logic environmentLogic) found() bool {
	return len(logic.files) > 0 || len(logic.tests) > 0
}

// sources are the files that hold the logic.
func (logic environmentLogic) sources() []string {
	return slices.Compact(slices.Sorted(slices.Values(append(slices.Clone(logic.files), slices.Collect(maps.Keys(logic.tests))...))))
}

// patterns are the patterns of the environment names that the sourced
// files test, sorted.
func (logic environmentLogic) patterns() []string {
	var patterns []string

	for _, found := range logic.tests {
		patterns = append(patterns, found...)
	}

	return slices.Compact(slices.Sorted(slices.Values(patterns)))
}

// detectEnvironmentLogic looks for the logic of environments that the
// migration does not evaluate in the sourced files and next to them.
// directory and sources are absolute, with links resolved.
func detectEnvironmentLogic(directory string, sources map[string]bool, listed []string) environmentLogic {
	logic := environmentLogic{tests: map[string][]string{}}
	relative := func(file string) string {
		if name, err := filepath.Rel(directory, file); err == nil && filepath.IsLocal(name) {
			return filepath.ToSlash(name)
		}

		return file
	}

	directories := map[string]bool{}

	for _, file := range slices.Sorted(maps.Keys(sources)) {
		directories[filepath.Dir(file)] = true
		data, err := os.ReadFile(file)

		if err != nil {
			continue
		}

		text := string(data)
		found := map[string]bool{}

		for _, match := range environmentTest.FindAllStringSubmatch(text, -1) {
			found[match[1]+"*"] = true
		}

		if environmentCase.MatchString(text) {
			for _, match := range caseLabel.FindAllStringSubmatch(text, -1) {
				found[match[1]+"*"] = true
			}
		}

		if len(found) > 0 {
			logic.tests[relative(file)] = slices.Sorted(maps.Keys(found))
		}
	}

	for _, folder := range slices.Sorted(maps.Keys(directories)) {
		entries, err := os.ReadDir(folder)

		if err != nil {
			continue
		}

		for _, entry := range entries {
			match := environmentFile.FindStringSubmatch(entry.Name())
			file := filepath.Join(folder, entry.Name())

			if match != nil && entry.Type().IsRegular() && !sources[file] && match[1] != "local" && !slices.Contains(listed, match[1]) {
				logic.files = append(logic.files, relative(file))
			}
		}
	}

	return logic
}

// sample evaluates an environment for each pattern, such as pr-1 for pr-*,
// and lists the settings in which it differs from the base environment.
func (logic *environmentLogic) sample(ctx context.Context, evaluator LegacyEvaluator, runs map[string]LegacyRun, base string) {
	for _, pattern := range logic.patterns() {
		name := strings.TrimSuffix(pattern, "*") + "1"

		if _, evaluated := runs[name]; evaluated || !ValidName(name) || len(logic.samples) == maxSamples {
			continue
		}

		sample := environmentSample{name: name, pattern: pattern, base: base}
		run, err := evaluator.Evaluate(ctx, name)

		if err != nil {
			sample.problem = err
		} else {
			sample.differs = differentSettings(run.Variables, runs[base].Variables)
		}

		logic.samples = append(logic.samples, sample)
	}
}

// differentSettings lists the plugin settings that differ between two
// evaluations, leaving out the environment names themselves.
func differentSettings(variables, base map[string]string) []string {
	all := map[string]bool{}

	for name := range variables {
		all[name] = true
	}

	for name := range base {
		all[name] = true
	}

	var names []string

	for _, name := range slices.Sorted(maps.Keys(all)) {
		value, found := variables[name]
		baseValue, baseFound := base[name]

		switch {
		case value == baseValue && found == baseFound:
		case !LegacyVariable(name) || bashState.MatchString(name) || slices.Contains(hostSettings, name):
		case name == "taito_env" || name == "taito_target_env":
		default:
			names = append(names, name)
		}
	}

	return names
}

// noteEnvironmentLogic reports the logic of environments that the
// migration does not evaluate.
func (m *migrator) noteEnvironmentLogic() {
	const consequence = "taito.yaml cannot express environments by pattern, so these environments do not work " +
		"through the Go version or its compatibility runtime until it can; --write needs --force"

	for _, file := range m.logic.files {
		m.note(NoteReview, file, "no migrated environment sources this environment file. "+consequence, "")
	}

	for file, patterns := range m.logic.tests {
		m.note(NoteReview, file, "tests taito_env or taito_target_env against "+strings.Join(patterns, ", ")+". "+consequence, "")
	}

	for _, sample := range m.logic.samples {
		switch {
		case sample.problem != nil:
			problem, _, _ := strings.Cut(sample.problem.Error(), "\n")
			m.note(NoteReview, sample.name, fmt.Sprintf("evaluating this sample of %s failed: %s", sample.pattern, problem), "")
		case len(sample.differs) == 0:
			m.note(NoteReview, sample.name, fmt.Sprintf("this sample of %s has the settings of %s", sample.pattern, sample.base), "")
		default:
			m.note(NoteReview, sample.name, fmt.Sprintf("this sample of %s differs from %s in %s", sample.pattern, sample.base,
				strings.Join(sample.differs, ", ")), "")
		}
	}
}
