package project

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// The migration evaluates taito-config.sh only for the environments of
// taito_environments and local, so the logic that configures other
// environments by their name, such as pr-123 or f-login, is lost. These
// heuristics find the common forms of that logic in Bash projects:
//
//   - environmentFile: an env-NAME.sh file next to a sourced file, which no
//     migrated environment sourced and whose NAME is not an environment of
//     taito_environments, such as scripts/taito/env-pr.sh;
//
//   - environmentTest: a test of taito_env or taito_target_env against a
//     glob with a literal prefix in a sourced file, such as
//     [[ ${taito_target_env} == "pr-"* ]];
//
//   - caseLabel: a case label with a literal prefix, such as f-*), in a
//     sourced file that has a case statement on taito_env or
//     taito_target_env (the label may belong to another case statement of
//     the same file).
//
//   - environmentMatch: a regular expression that starts with a literal
//     prefix, such as [[ ${taito_target_env} =~ ^pr-[0-9]+$ ]].
//
// They miss logic written in other ways, such as a regular expression
// without a literal prefix, and they may report a test that only picks a
// value. Either way
// the report asks for a review.
var (
	environmentFile = regexp.MustCompile(`^env-([A-Za-z0-9_-]+)\.sh$`)
	environmentTest = regexp.MustCompile(
		`\$\{?(?:taito_target_env|taito_env)\}?"?\s*(?:==?|!=)\s*"?([A-Za-z0-9][A-Za-z0-9_-]*)"?\*`,
	)
	environmentMatch = regexp.MustCompile(
		`\$\{?(?:taito_target_env|taito_env)\}?"?\s*=~\s*["']?\^?([A-Za-z0-9][A-Za-z0-9_]*-)`,
	)
	environmentCase = regexp.MustCompile(
		`\bcase\s+"?\$\{?(?:taito_target_env|taito_env)\}?"?\s+in\b`,
	)
	caseLabel = regexp.MustCompile(`(?m)^\s*\(?"?([A-Za-z0-9][A-Za-z0-9_-]*)"?\*\s*\)`)
)

// maxPatterns limits the patterns whose samples are evaluated.
const maxPatterns = 5

// environmentLogic is what the configuration does for environments that
// the migration does not evaluate.
type environmentLogic struct {
	// directory is the project directory, with links resolved.
	directory string
	// files are the env-NAME.sh files that no migrated environment sourced,
	// relative to the project directory.
	files []string
	// tests are the patterns of the environment names that each sourced
	// file tests, by the file relative to the project directory.
	tests map[string][]string
	// samples are the evaluated samples of the patterns.
	samples []environmentSample
}

// environmentSample is a pattern with its two sample environments, see
// sampleSuffix, and how they differ from the base environment.
type environmentSample struct {
	pattern, base string
	// name is the sample that the pattern is written from, and check the
	// one that it is checked with.
	name, check string
	runs        map[string]LegacyRun
	differs     []string
	problem     error
	// template tells that only the generic files of the Bash project
	// template set the pattern up, as an environment of its own; see
	// templateOnly.
	template bool
}

// templateFiles is the directory of the generic configuration files of
// the Bash project templates, such as scripts/taito/config/main.sh, which
// `taito upgrade` replaces: the project's own settings are elsewhere.
const templateFiles = "scripts/taito/config/"

// templateOnly tells whether only the generic code of the Bash project
// template sets up the environments of sample, such as the f-* (feature
// branch) and h-* (hotfix branch) environments of full-stack-template,
// which a project gets whether it uses them or not. That is so when none
// of these holds:
//
//   - the samples run as an environment of taito_environments, as pr-*
//     runs as dev with taito_env=dev;
//   - a sourced file outside the template's generic files tests the
//     pattern, so the project wrote that logic itself;
//   - a sample sources a file that no migrated environment sources, such
//     as scripts/taito/env-pr.sh: the project has settings of its own for
//     the pattern.
func (logic environmentLogic) templateOnly(
	sample environmentSample,
	listed []string,
	sources map[string]bool,
) bool {
	for _, run := range sample.runs {
		if slices.Contains(listed, run.Variables["taito_env"]) {
			return false
		}

		for _, file := range run.Sources {
			if !sources[file] {
				return false
			}
		}
	}

	for file, patterns := range logic.tests {
		if slices.Contains(patterns, sample.pattern) && !strings.HasPrefix(file, templateFiles) {
			return false
		}
	}

	return true
}

// names are the sample environments, the one that the pattern is written
// from first.
func (sample environmentSample) names() []string { return []string{sample.name, sample.check} }

func (logic environmentLogic) found() bool {
	return len(logic.files) > 0 || len(logic.tests) > 0
}

// sources are the files that hold the logic.
func (logic environmentLogic) sources() []string {
	return slices.Compact(
		slices.Sorted(
			slices.Values(
				append(slices.Clone(logic.files), slices.Collect(maps.Keys(logic.tests))...),
			),
		),
	)
}

// unconverted are the files that hold logic which the converted patterns
// do not cover: an env-NAME.sh file that neither a migrated environment
// nor the sample of a converted pattern sources, and a file that tests a
// pattern that was not converted. converted includes the patterns left out
// on purpose, see templateOnly: they are not lost.
func (logic environmentLogic) unconverted(converted []string) []string {
	covered := map[string]bool{}

	for _, sample := range logic.samples {
		if !slices.Contains(converted, sample.pattern) {
			continue
		}

		for _, run := range sample.runs {
			for _, file := range run.Sources {
				if name, err := filepath.Rel(logic.directory, file); err == nil {
					covered[filepath.ToSlash(name)] = true
				}
			}
		}
	}

	var sources []string

	for _, file := range logic.files {
		if !covered[file] {
			sources = append(sources, file)
		}
	}

	for file, patterns := range logic.tests {
		if slices.ContainsFunc(
			patterns,
			func(pattern string) bool { return !slices.Contains(converted, pattern) },
		) {
			sources = append(sources, file)
		}
	}

	return slices.Compact(slices.Sorted(slices.Values(sources)))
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
func detectEnvironmentLogic(
	directory string,
	sources map[string]bool,
	listed []string,
) environmentLogic {
	logic := environmentLogic{directory: directory, tests: map[string][]string{}}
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

		for _, match := range environmentMatch.FindAllStringSubmatch(text, -1) {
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

			if match != nil && entry.Type().IsRegular() && !sources[file] && match[1] != "local" &&
				!slices.Contains(listed, match[1]) {
				logic.files = append(logic.files, relative(file))
			}
		}
	}

	return logic
}

// sample evaluates the two sample environments of each pattern, such as
// pr-8642 and pr-73 for pr-*, and lists the settings in which the first
// differs from the base environment. listed is taito_environments, and
// sources the files that the migrated environments source, for
// templateOnly.
func (logic *environmentLogic) sample(
	ctx context.Context,
	evaluator LegacyEvaluator,
	runs map[string]LegacyRun,
	base string,
	listed []string,
	sources map[string]bool,
) {
	for _, pattern := range logic.patterns() {
		if len(logic.samples) == maxPatterns {
			break
		}

		prefix := strings.TrimSuffix(pattern, "*")
		sample := environmentSample{
			pattern: pattern,
			base:    base,
			name:    prefix + sampleSuffix,
			check:   prefix + checkSuffix,
			runs:    map[string]LegacyRun{},
		}

		if !IsEnvironmentPattern(pattern) {
			sample.problem = errors.New("taito.yaml needs a pattern whose prefix ends in -, . or _")
		}

		for _, name := range sample.names() {
			if sample.problem != nil {
				break
			}

			sample.runs[name], sample.problem = evaluator.Evaluate(ctx, name)
		}

		if sample.problem == nil {
			sample.differs = differentSettings(
				sample.runs[sample.name].Variables,
				runs[base].Variables,
			)
			sample.template = logic.templateOnly(sample, listed, sources)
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

// lostEnvironments is what --write without --accept-lost-environments
// refuses to lose.
const lostEnvironments = "these environments do not work with taito.yaml; " +
	"--write needs --accept-lost-environments"

// noteEnvironmentLogic reports the logic of environments that the
// migration does not evaluate: the patterns that it converted, and why
// it did not convert the rest. converted are the patterns written, and
// rejected tells why the others were not.
func (m *migrator) noteEnvironmentLogic(converted []string, rejected map[string]string) {
	reasons := map[string]string{}
	left := m.leftOut()

	m.noteUnlisted()

	if len(left) > 0 {
		m.noteWith(
			noteDetail{
				summary: "Left out " + joinAnd(
					left,
				) + ", which only the project template of the Bash version sets up. " +
					"Add --include-template-patterns if the project uses them.",
				guide: guideTemplate,
			},
			NoteReview,
			"environments",
			fmt.Sprintf(
				"left out %s: only the generic files of the Bash project template (%s) set them up, "+
					"as environments of their own that taito_environments does not list, and the project has no settings of its own for them; "+
					"add them with --include-template-patterns",
				strings.Join(left, ", "),
				strings.Join(m.templateSources(left), ", "),
			),
			"",
		)
	}

	for _, sample := range m.logic.samples {
		switch {
		case slices.Contains(left, sample.pattern):
			continue
		case !slices.Contains(converted, sample.pattern) && slices.Contains(m.defined, sample.pattern):
			m.noteWith(
				noteDetail{
					summary: "Not converted; taito.yaml defines it already, so its environments keep working.",
					guide:   guideNamedEnvs,
				},
				NoteReview,
				"environments."+sample.pattern,
				"not converted to a pattern, and the taito.yaml of the project defines it already, so its "+
					"environments keep working: check it against taito-config.sh with --check",
				"",
			)

			continue
		case slices.Contains(converted, sample.pattern):
			m.noteWith(
				noteDetail{
					summary: "from " + sample.name + ", checked against " + sample.check,
					guide:   guideNamedEnvs,
				},
				NoteMapped,
				"environments."+sample.pattern,
				fmt.Sprintf("from the evaluation of %s, checked against %s: "+
					"taito.yaml gives both the settings of taito-config.sh, with ${env.name} and ${env.suffix} in place of the name",
					sample.name, sample.check),
				"",
			)
		case sample.problem != nil:
			problem, _, _ := strings.Cut(sample.problem.Error(), "\n")
			reasons[sample.pattern] = "evaluating " + sample.name + " failed: " + problem
		case rejected[sample.pattern] != "":
			reasons[sample.pattern] = rejected[sample.pattern]
		}

		if reason := reasons[sample.pattern]; reason != "" {
			differs := "has the settings of " + sample.base

			if len(sample.differs) > 0 {
				differs = "differs from " + sample.base + " in " + strings.Join(
					sample.differs,
					", ",
				)
			}

			m.noteWith(
				noteDetail{guide: guideNamedEnvs},
				NoteReview,
				"environments."+sample.pattern,
				"not converted to a pattern: "+reason+"; "+sample.name+" "+differs,
				"",
			)
		}
	}

	for _, pattern := range m.logic.patterns() {
		if _, sampled := reasons[pattern]; !sampled && !slices.Contains(converted, pattern) &&
			!slices.Contains(left, pattern) && !slices.Contains(m.defined, pattern) &&
			!slices.ContainsFunc(
				m.logic.samples,
				func(sample environmentSample) bool { return sample.pattern == pattern },
			) {
			reasons[pattern] = fmt.Sprintf(
				"the migration converts at most %d patterns",
				maxPatterns,
			)
			m.noteWith(
				noteDetail{guide: guideNamedEnvs},
				NoteReview,
				"environments."+pattern,
				"not converted to a pattern: "+reasons[pattern],
				"",
			)
		}
	}

	covered := slices.Concat(converted, left, m.defined)
	unconverted := m.logic.unconverted(covered)

	for _, file := range m.logic.files {
		if slices.Contains(unconverted, file) {
			m.noteWith(
				noteDetail{
					summary: "No migrated environment or converted pattern sources this file, so its " +
						"environments stop working; --write needs --accept-lost-environments.",
					guide: guideNamedEnvs,
				},
				NoteReview,
				file,
				"neither a migrated environment nor a converted pattern sources this environment file, so "+
					"taito.yaml cannot run it. "+lostEnvironments,
				"",
			)
		}
	}

	for file, patterns := range m.logic.tests {
		lost := slices.DeleteFunc(
			slices.Clone(patterns),
			func(pattern string) bool { return slices.Contains(covered, pattern) },
		)

		if len(lost) > 0 {
			m.noteWith(
				noteDetail{
					summary: "Tests the environment against " + joinAnd(
						lost,
					) + ", which no pattern " +
						"covers, so those environments stop working; --write needs --accept-lost-environments.",
					guide: guideNamedEnvs,
				},
				NoteReview,
				file,
				"tests taito_env or taito_target_env against "+strings.Join(lost, ", ")+
					", which the migration did not convert to patterns (see environments.PATTERN). "+lostEnvironments,
				"",
			)
		}
	}
}

// noteUnlisted reports the environments that the configuration tests by
// name and taito_environments does not list, such as canary, which the
// migration leaves out: a person decides whether the project deploys them.
func (m *migrator) noteUnlisted() {
	for _, name := range slices.Sorted(maps.Keys(m.unlisted)) {
		other := m.unlisted[name]
		selection := strings.Join(append(slices.Clone(m.listed), name), ",")
		why := "taito-config.sh runs " + name + " with the settings of " + other +
			", and taito_environments does not list it; many projects never deploy it"

		m.noteWith(
			noteDetail{
				summary: "Left out " + name + ", which taito_environments does not list. " +
					"Add --env " + selection + " if the project deploys it.",
				guide: guideUnlisted,
			},
			NoteReview,
			"environments."+name,
			"left out: "+why+"; add it with --env "+selection+
				" or --include-template-patterns",
			"",
		)

		if m.cleanMode {
			m.checklist.add(ChecklistItem{
				ID:    "unlisted-environment:" + name,
				Kind:  ItemDecide,
				Title: "Decide whether the project has the environment " + name,
				Why:   why + ", so the migration left it out",
				Do: "If the project deploys " + name + ", migrate again with --env " + selection +
					", which writes it as an environment that extends " + other +
					". Otherwise mark this as done.",
				Guide: guideUnlisted,
			})
		}
	}
}

// leftOut are the patterns that the migration leaves out because only the
// template sets them up, see templateOnly, unless --include-template-patterns
// asks for them.
func (m *migrator) leftOut() []string {
	var left []string

	for _, sample := range m.logic.samples {
		if sample.template && !m.templatePatterns {
			left = append(left, sample.pattern)
		}
	}

	return slices.Compact(slices.Sorted(slices.Values(left)))
}

// templateSources are the template files that test patterns.
func (m *migrator) templateSources(patterns []string) []string {
	var files []string

	for file, tested := range m.logic.tests {
		if slices.ContainsFunc(
			tested,
			func(pattern string) bool { return slices.Contains(patterns, pattern) },
		) {
			files = append(files, file)
		}
	}

	return slices.Sorted(slices.Values(files))
}

// DefinedPatterns returns the environment patterns of the taito.yaml at
// path, such as pr-*, or nil when it does not exist or does not parse.
func DefinedPatterns(path string) []string { return definedEnvironments(path, true) }

// DefinedNames returns the environments that the taito.yaml at path
// defines by name, or nil when it does not exist or does not parse.
func DefinedNames(path string) []string { return definedEnvironments(path, false) }

// definedEnvironments returns the keys of environments in the taito.yaml
// at path that are patterns, or those that are names.
func definedEnvironments(path string, pattern bool) []string {
	data, err := os.ReadFile(path)

	if err != nil {
		return nil
	}

	var document struct {
		Environments map[string]any `yaml:"environments"`
	}

	if yaml.Unmarshal(data, &document) != nil {
		return nil
	}

	var patterns []string

	for key := range document.Environments {
		if IsEnvironmentPattern(key) == pattern {
			patterns = append(patterns, key)
		}
	}

	return slices.Sorted(slices.Values(patterns))
}

// environmentEqual matches a test of taito_target_env or taito_env against
// one name, such as [[ ${taito_target_env} == "canary" ]], by the name.
var environmentEqual = regexp.MustCompile(
	`\$\{?(?:taito_target_env|taito_env)\}?"?\s*==?\s*["']?([A-Za-z0-9][A-Za-z0-9_-]*)["']?\s*(?:\]|;|\)|&&|\|\||$)`,
)

// testedNames returns the environment names that the sourced files test
// one by one and that taito_environments does not list, such as canary,
// which full-stack-template runs with the settings of prod. sources are
// absolute.
func testedNames(sources map[string]bool, listed []string) []string {
	names := map[string]bool{}

	for file := range sources {
		data, err := os.ReadFile(file)

		if err != nil {
			continue
		}

		for _, match := range environmentEqual.FindAllStringSubmatch(string(data), -1) {
			if name := match[1]; name != LocalEnvironment && !slices.Contains(listed, name) &&
				ValidName(name) {
				names[name] = true
			}
		}
	}

	return slices.Sorted(maps.Keys(names))
}

// runsAs returns the environment of taito_environments whose settings an
// evaluated environment runs with, such as prod for canary, or "" when it
// runs with its own.
func runsAs(name string, run LegacyRun, listed []string) string {
	env := run.Variables["taito_env"]

	if env == "" || env == name || env == LocalEnvironment || !slices.Contains(listed, env) {
		return ""
	}

	return env
}
