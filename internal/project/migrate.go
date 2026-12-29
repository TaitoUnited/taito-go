package project

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/TaitoUnited/taito-go/internal/cliname"
	"github.com/TaitoUnited/taito-go/internal/extension"
)

// Note kinds of a migration report.
const (
	NoteMapped  = "mapped"
	NoteKept    = "kept"
	NoteDropped = "dropped"
	NoteReview  = "review"
)

// MigrationNote tells where a setting went, or why it did not.
type MigrationNote struct {
	Kind    string
	Subject string
	Message string
	// Environments are the environments that the note applies to, or nil
	// for all of them.
	Environments []string
	// Names are the settings that a summary note stands for.
	Names []string
	// Summary says the note in a few words, for a report with little
	// room, or is empty when Message is short already.
	Summary string
	// Guide is the address of the section of the migration guide that
	// explains the note, if there is one.
	Guide string
}

// Migration is a taito.yaml converted from an evaluated taito-config.sh.
type Migration struct {
	Environments []string
	YAML         []byte
	// Variables is the number of settings in the base legacy.variables.
	Variables int
	Notes     []MigrationNote
	// Problem is why the converted configuration does not load, if it
	// does not.
	Problem error
	// Patterns are the environment patterns that the migration wrote, such
	// as pr-*.
	Patterns []string
	// Lost are the files of the configuration that set up environments by
	// their name, such as pr-123, that the patterns do not cover: those
	// environments stop working with taito.yaml.
	Lost []string
	// LeftOut are the patterns that only the Bash project template sets up,
	// such as f-*, and the environments that taito_environments does not
	// list, such as canary, which the migration leaves out on purpose: they
	// are not lost.
	LeftOut []string
	// Edits are the mechanical edits of project files that go with the
	// taito.yaml, which ApplyEdits makes.
	Edits []FileEdit
	// Checklist is what a person must still do, in order.
	Checklist []ChecklistItem
	// Dropped are the settings that the taito.yaml leaves out because
	// neither a project file nor a section reads them.
	Dropped []string
}

// MigrateOptions select what MigrateLegacy converts.
type MigrateOptions struct {
	// Environments limits the environments; local is always one of them.
	Environments []string
	// TemplatePatterns also writes the environment patterns that only the
	// generic files of the Bash project template set up, such as f-* and
	// h-*, and the environments that the configuration tests by name and
	// taito_environments does not list, such as canary, which are left out
	// by default.
	TemplatePatterns bool
	// KnownCommand tells whether the Go version has the command of the
	// words, such as database import, for the commands that scripts run.
	KnownCommand func(words []string) bool
	// ToolsVersion is the version of the taito-tools image that replaces
	// the images of the Bash version in CI workflows.
	ToolsVersion string
	// Defined are the environment patterns that the taito.yaml of the
	// project defines already, such as pr-* that a person wrote after an
	// earlier migration: the environments that they cover are not lost.
	Defined []string
	// DefinedNames are the environments that it defines by name: one of
	// them that taito_environments does not list, such as canary written
	// by an earlier run with --env, is not reported as left out again.
	DefinedNames []string
}

// MigrateLegacy evaluates taito-config.sh for local, the environment of
// the runtime when a command names none, to read taito_environments, and
// then for every other environment, and converts the results. Local is
// always one of the environments, as a command without --env runs in
// local and must not get the base configuration, that of another
// environment.
func MigrateLegacy(
	ctx context.Context,
	evaluator LegacyEvaluator,
	options MigrateOptions,
) (Migration, error) {
	environments := options.Environments
	base, err := evaluator.Evaluate(ctx, "local")

	if err != nil {
		return Migration{}, err
	}

	listed := strings.Fields(base.Variables["taito_environments"])
	selected := environments

	if len(selected) == 0 {
		selected = listed
	}

	if !slices.Contains(selected, LocalEnvironment) {
		selected = append(slices.Clone(selected), LocalEnvironment)
	}

	runs := make(map[string]LegacyRun, len(selected))
	sources := map[string]bool{}

	for _, file := range base.Sources {
		sources[file] = true
	}

	// An environment that the configuration tests by its name and runs with
	// the settings of a listed one, such as canary with those of prod, is
	// an environment that taito_environments does not list. Many projects
	// never use the ones of the project template, so it is left out unless
	// TemplatePatterns asks for it or --env names it.
	var named []string

	unlisted := map[string]string{}

	if len(environments) == 0 {
		for _, name := range testedNames(sources, listed) {
			run, err := evaluator.Evaluate(ctx, name)

			switch {
			case err != nil || runsAs(name, run, listed) == "":
			case slices.Contains(options.DefinedNames, name):
			case options.TemplatePatterns:
				runs[name] = run
				named = append(named, name)
				selected = append(selected, name)
			default:
				unlisted[name] = runsAs(name, run, listed)
			}
		}
	}

	for _, name := range selected {
		if !ValidName(name) {
			return Migration{}, fmt.Errorf("invalid environment name %q", name)
		}

		switch {
		case name == "local":
			runs[name] = base
		case slices.Contains(named, name):
		default:
			if runs[name], err = evaluator.Evaluate(ctx, name); err != nil {
				return Migration{}, err
			}
		}

		for _, file := range runs[name].Sources {
			sources[file] = true
		}
	}

	directory := filepath.Dir(evaluator.File)

	if absolute, err := filepath.Abs(directory); err == nil {
		directory = absolute
	}

	m := migrator{
		directory:        directory,
		home:             evaluator.Home,
		listed:           listed,
		templatePatterns: options.TemplatePatterns,
		defined:          options.Defined,
		unlisted:         unlisted,
	}
	m.knownCommand = options.KnownCommand
	m.toolsVersion = cmp.Or(options.ToolsVersion, "1.0.0")
	m.sources = slices.Sorted(maps.Keys(sources))

	// The sources have their links resolved, and so must the files.
	references := scanProject(ctx, evaluator.Runner, realPath(directory), sources)
	m.references = &references
	m.logic = detectEnvironmentLogic(realPath(directory), sources, listed)

	if m.logic.found() && len(runs) > 0 {
		m.logic.sample(
			ctx,
			evaluator,
			runs,
			m.reference(slices.Sorted(maps.Keys(runs))),
			listed,
			sources,
		)
	}

	// The conversion with a legacy section tells which patterns reproduce
	// what taito-config.sh exports; the one without it then writes those.
	migration, rejected, err := convertWithPatterns(m, runs)

	if err != nil {
		return migration, err
	}

	names := func(name string) bool { return LegacyVariable(name) || commandState[name] != "" }
	usage := scanUsage(ctx, evaluator.Runner, realPath(directory), sources, names)
	m.usage = &usage
	m.cleanMode = true
	m.rejected = rejected
	migration, _, err = convertWithPatterns(m, runs)

	return migration, err
}

// convertWithPatterns converts the environments with every pattern whose
// samples were evaluated, and again without the patterns that the check
// of the result rejects, until it rejects none.
func convertWithPatterns(
	m migrator,
	runs map[string]LegacyRun,
) (Migration, map[string]string, error) {
	if m.rejected == nil {
		m.rejected = map[string]string{}
	}

	for {
		migration, rejected, err := convertLegacy(m, runs)

		if err != nil || len(rejected) == 0 {
			return migration, m.rejected, err
		}

		maps.Copy(m.rejected, rejected)
	}
}

// reference returns the environment whose settings become the base
// configuration: the first one of taito_environments other than local.
func (m *migrator) reference(environments []string) string {
	for _, name := range m.listed {
		if name != "local" && slices.Contains(environments, name) {
			return name
		}
	}

	return environments[0]
}

// migrator converts the evaluated settings of a project.
type migrator struct {
	directory, home string
	// listed is taito_environments without an environment.
	listed []string
	notes  map[[3]string]map[string]bool
	// details are the summaries and guide sections of notes, by note.
	details map[[3]string]noteDetail
	// noZone keeps zone settings in legacy.variables.
	noZone bool
	// plugins are the version 2 plugins of local extensions by name, as
	// manifest paths relative to the project.
	plugins map[string]string
	// provided are the plugins of the local extensions, by name.
	provided map[string]bool
	// references are what the project files other than the sourced
	// configuration refer to, or nil to keep every setting.
	references *projectReferences
	// internal are the settings that only the configuration reads, and
	// empty those that are empty in every environment.
	internal, empty []string
	// referenced are the settings that only a project file reads, by the
	// file.
	referenced map[string][]string
	// logic is what the configuration does for environments that the
	// migration does not evaluate.
	logic environmentLogic
	// rejected tells why the patterns of logic that are not written were
	// rejected, by pattern.
	rejected map[string]string
	// unlisted are the environments that the configuration tests by name,
	// runs with the settings of a listed one and does not list, such as
	// canary, which the migration leaves out: each with the environment it
	// runs as, such as prod.
	unlisted map[string]string
	// templatePatterns writes the patterns that only the Bash project
	// template sets up too, see templateOnly.
	templatePatterns bool
	// defined are the patterns that the taito.yaml of the project defines
	// already, see MigrateOptions.Defined.
	defined []string
	// composeWritten tells that the migration wrote a compose section.
	composeWritten bool
	// kubernetes tells that the project uses Kubernetes through
	// taito_namespace.
	kubernetes bool
	// rendered are the files that the deployments render, relative to the
	// project; see unsetSettings.
	rendered map[string]bool
	// renderedKinds tells whether a rendered file is a Helm or a
	// Terraform file.
	renderedKinds map[string]string
	// emptyVariables are the settings that get an empty variable in the
	// environments that do not set them; see emptyDefaults.
	emptyVariables map[string]bool
	// proxyInstances are the instances of the databases with a Kubernetes
	// proxy, by environment and database, whose targets cleanDocument adds.
	proxyInstances map[string]map[string]string
	// unmappedSecrets tells that an environment lists secrets in
	// taito_secrets whose store the migration cannot tell.
	unmappedSecrets bool
	// localOff are the remote sections that environments.local sets to
	// null, and localKubernetes tells that the Bash version uses Kubernetes in local, so
	// that kubernetes is not one of them.
	localOff        []string
	localKubernetes bool
	// sources are the files that the configuration sourced.
	sources []string
	// cleanMode writes a taito.yaml without a legacy section, with what
	// cleanState collects.
	cleanMode bool
	cleanState
}

// section is a part of a document that is kept or overridden as a whole,
// because it is only valid with all its fields.
type section map[string]any

func (m *migrator) note(kind, subject, message, environment string) {
	key := [3]string{kind, subject, message}

	if m.notes[key] == nil {
		m.notes[key] = map[string]bool{}
	}

	m.notes[key][environment] = true
}

// noteDetail is what a note says besides its message: see
// MigrationNote.Summary and MigrationNote.Guide.
type noteDetail struct {
	summary, guide string
}

// noteWith adds a note, as note does, with its summary and guide section.
func (m *migrator) noteWith(detail noteDetail, kind, subject, message, environment string) {
	m.note(kind, subject, message, environment)

	if m.details == nil {
		m.details = map[[3]string]noteDetail{}
	}

	m.details[[3]string{kind, subject, message}] = detail
}

// candidates are the samples of the patterns that may be written: both
// samples were evaluated, the pattern was not rejected, and it is not left
// out (leftOut).
func (m *migrator) candidates() []environmentSample {
	left := m.leftOut()

	return slices.DeleteFunc(slices.Clone(m.logic.samples), func(sample environmentSample) bool {
		return sample.problem != nil || m.rejected[sample.pattern] != "" ||
			slices.Contains(left, sample.pattern)
	})
}

// convertLegacy converts the evaluated environments and the candidate
// patterns. It returns the patterns that the check of the result rejects,
// with the reason, and then the migration is not final.
func convertLegacy(m migrator, runs map[string]LegacyRun) (Migration, map[string]string, error) {
	environments := slices.Sorted(maps.Keys(runs))

	if len(environments) == 0 {
		return Migration{}, nil, errors.New("no environments to migrate")
	}

	m.notes = map[[3]string]map[string]bool{}
	m.plugins = m.extensionPlugins(runs)
	kept := make(map[string]map[string]string, len(runs))
	samples := map[string]map[string]string{}
	candidates := m.candidates()

	for _, name := range environments {
		kept[name] = m.clean(name, runs[name])
	}

	for _, sample := range candidates {
		for _, name := range sample.names() {
			samples[name] = quiet(
				&m,
				func() map[string]string { return m.clean(name, sample.runs[name]) },
			)
		}
	}

	// The samples count as environments for what is dropped, so that a
	// setting that only they set is not dropped as empty.
	all := maps.Clone(kept)
	maps.Copy(all, samples)

	if m.cleanMode {
		sampled := maps.Clone(runs)

		for _, sample := range candidates {
			maps.Copy(sampled, sample.runs)
		}

		m.full = make(map[string]map[string]string, len(all))

		for name, variables := range all {
			m.full[name] = m.fullSettings(name, variables, sampled[name])
		}

		m.prepareClean(sampled)
	}

	m.internal, m.empty = nil, nil
	m.prune(all)

	// The loader exports the sorted environments of taito.yaml, local
	// included, unless legacy.variables sets taito_environments.
	if len(m.listed) > 0 && !slices.Equal(m.listed, environments) && !m.cleanMode {
		for _, variables := range all {
			variables["taito_environments"] = strings.Join(m.listed, " ")
		}
	}

	// The zone section is root-only, so the environments must agree on it.
	zones := map[Zone]bool{}

	for _, name := range environments {
		if kept[name]["taito_type"] == "zone" {
			zones[*zoneFromVariables(maps.Clone(kept[name]))] = true
		} else {
			zones[Zone{}] = true
		}
	}

	if m.noZone = len(zones) > 1; m.noZone && m.cleanMode {
		m.checklist.add(ChecklistItem{
			ID:    "zone",
			Kind:  ItemDecide,
			Title: "Write the zone section by hand",
			Why:   "the zone settings differ between environments, and taito.yaml has one zone section",
			Do:    "Add zone with name, provider, region and stateBucket, or split the zones into directories.",
			Guide: MigrationGuide,
		})
	} else if m.noZone {
		m.note(
			NoteReview,
			"zone",
			"the zone settings differ between environments; they stay in legacy.variables",
			"",
		)
	}

	documents := make([]map[string]any, len(environments))
	converted := map[string][]string{}

	for index, name := range environments {
		documents[index] = m.document(name, kept[name], converted)

		if name == LocalEnvironment {
			if compose := m.compose(runs[name].Variables); compose != nil {
				documents[index]["compose"] = compose
			}
		}
	}

	reference := slices.Index(environments, m.reference(environments))
	rejected := map[string]string{}
	patterns := map[string]map[string]any{}

	for _, sample := range candidates {
		override, reason := m.patternOverride(
			sample,
			samples,
			environments,
			documents,
			reference,
			converted,
		)

		if reason != "" {
			rejected[sample.pattern] = reason
			continue
		}

		patterns[sample.pattern] = override
	}

	if len(rejected) > 0 {
		return Migration{}, rejected, nil
	}

	if m.cleanMode {
		m.unsetSettings()
		m.renderedEdits()
	}

	// The base configuration is that of the first environment of
	// taito_environments, which environments that taito.yaml does not
	// define, such as feature branches, are most like.
	base := documents[reference]
	overrides := map[string]any{}

	for index, name := range environments {
		overrides[name] = difference(documents[index], base)

		// An environment that runs with the settings of another, such as
		// canary with those of prod, extends it.
		other := runsAs(name, runs[name], m.listed)

		if target := slices.Index(environments, other); target >= 0 && target != reference {
			override := difference(documents[index], documents[target])
			override["extends"] = other
			overrides[name] = override

			m.noteWith(
				noteDetail{
					summary: "runs with the settings of " + other + ", so it extends " + other,
					guide:   guideNamedEnvs,
				},
				NoteMapped,
				"environments."+name,
				"taito-config.sh runs "+name+" with the settings of "+other+" (taito_env="+other+
					"), so environments."+name+" extends "+other+" and sets what differs",
				"",
			)
		}
	}

	// The base configuration is that of a remote environment, so local
	// turns off its remote sections: what the user adds to the base later
	// must not reach a remote provider with --env local.
	if local, found := overrides[LocalEnvironment].(map[string]any); found &&
		environments[reference] != LocalEnvironment {
		m.offLocal(local, kept[LocalEnvironment])

		// Without the runtime, a section that the base does not have needs
		// no null.
		if m.cleanMode {
			for _, name := range remoteSections {
				if value, set := local[name]; set && value == nil && base[name] == nil {
					delete(local, name)

					m.localOff = slices.DeleteFunc(
						m.localOff,
						func(off string) bool { return off == name },
					)
				}
			}
		}
	}

	sections := map[string]any{"version": 1}

	// The project of the Bash version names the project, when no environment changes it.
	if name := migratedName(base, overrides); name != "" {
		sections["name"] = name
	}

	if m.cleanMode && m.names.to["taito_project"] == TaitoProject {
		sections["name"] = m.full[environments[reference]]["taito_project"]
	}

	// taito.yaml replaces ${env.name} and ${env.suffix} in every string
	// value, so the values of taito-config.sh escape them. The patterns
	// escaped theirs.
	for name, override := range overrides {
		overrides[name] = escapeValues(override)
	}

	for pattern, override := range patterns {
		overrides[pattern] = override
	}

	keys := slices.Sorted(maps.Keys(overrides))

	if entries := m.pluginEntries(converted, keys); len(entries) > 0 {
		sections["plugins"] = entries
	}

	for key, value := range base {
		sections[key] = escapeValues(value)
	}

	sections["environments"] = overrides

	data, err := renderSections(sections)

	if err != nil {
		return Migration{}, nil, err
	}

	data = bytes.ReplaceAll(data, []byte(envName), []byte(NameVariable))

	// The secrets of each environment that follow one pattern take their
	// store settings from secretDefaults, when taito.yaml resolves them to
	// the same stores.
	if compact, reason := m.compactSecrets(
		data,
		sections,
		environments[reference],
	); compact != nil {
		data = compact
	} else if reason != "" {
		m.noteWith(
			noteDetail{guide: guideSecrets},
			NoteReview,
			"secretDefaults",
			"not written, so every secret names its store: "+reason,
			"",
		)
	}

	data = bytes.ReplaceAll(data, []byte(envName), []byte(NameVariable))

	if len(m.listed) == 0 && !m.cleanMode {
		m.note(
			NoteReview,
			"taito_environments",
			"taito-config.sh lists no environments; select them with --env",
			"",
		)
	}

	localOff := ""

	if len(m.localOff) > 0 {
		localOff = "; environments.local sets " + joinAnd(
			m.localOff,
		) + " to null, so that what you add to the base configuration " +
			"later does not reach a remote provider even with --env local: replace a null with local settings if the project runs that locally"
	}

	if m.localKubernetes {
		m.noteWith(
			noteDetail{
				summary: "The kubectl or helm plugin applies to local, so environments.local keeps kubernetes. " +
					"Give local its own context and namespace before you add kubernetes to the base.",
				guide: guideSections,
			},
			NoteReview,
			"kubernetes",
			"the kubectl or helm plugin applies to local, so environments.local does not set kubernetes to null: "+
				"give it its own kubernetes.context and kubernetes.namespace before you add kubernetes to the base configuration, "+
				"or --env local reaches the cluster of "+environments[reference],
			LocalEnvironment,
		)
	}

	written := slices.Sorted(maps.Keys(patterns))
	rejected, problem := m.verify(data, kept, samples, converted)

	switch {
	case len(rejected) > 0:
		return Migration{}, rejected, nil
	case problem != nil && len(written) > 0:
		// The patterns may be why taito.yaml does not load: convert without
		// them.
		first, _, _ := strings.Cut(problem.Error(), "\n")

		for _, pattern := range written {
			rejected[pattern] = "taito.yaml with the pattern does not load: " + first
		}

		return Migration{}, rejected, nil
	}

	localNull := ""

	if len(m.localOff) > 0 {
		localNull = ", which set " + joinAnd(m.localOff) + " to null"
	}

	m.noteWith(noteDetail{
		summary: "The base configuration is that of " + environments[reference] + "; a command without --env " +
			"runs in local, with the overrides of environments.local" + localNull + ". Check local with " +
			cliname.Command + " config explain.",
		guide: guideEnvironments,
	}, NoteReview, "environments", "the base configuration is that of "+environments[reference]+
		", and a command without --env runs in local, the base configuration with the overrides of environments.local; "+
		"Taito refuses an environment that taito.yaml neither defines nor matches with a pattern (such as pr-* for pr-123), "+
		"other than local"+localOff, "")
	m.noteEnvironmentLogic(written, m.rejected)

	scaffold := ""

	if !m.cleanMode {
		scaffold = m.noteSections(kept, environments[reference])
	}

	// The drafts are comments, so the configuration that verify loaded is
	// what the commands read.
	document := SpaceSections(data)

	if scaffold != "" {
		document = append(append(document, '\n'), scaffold...)
	}

	migration := Migration{
		Environments: environments,
		YAML:         document,
		Problem:      problem,
		Patterns:     written,
		Lost: m.logic.unconverted(
			slices.Concat(written, m.leftOut(), m.defined),
		),
		LeftOut: slices.Concat(m.leftOut(), slices.Sorted(maps.Keys(m.unlisted))),
	}

	if m.cleanMode {
		m.partsItem(document)
		m.cleanupItem()

		migration.Edits = m.edits
		migration.Checklist = m.checklist.sorted()
		migration.Dropped = m.droppedSettings()

		for _, name := range migration.Dropped {
			m.note(
				NoteDropped,
				name,
				"read by no project file, and in no section of taito.yaml",
				"",
			)
		}
	}

	migration.Notes = m.collect(environments)

	if legacy, ok := base["legacy"].(map[string]any); ok {
		variables, _ := legacy["variables"].(map[string]any)
		migration.Variables = len(variables)
	}

	return migration, nil, nil
}

// hostSettings describe the machine that runs taito, not the project.
var hostSettings = []string{"taito_host_uname", "taito_host_os"}

// bashState are variables that bash itself sets while it runs a script.
var bashState = regexp.MustCompile(
	`^(?:BASH[A-Z0-9_]*|EPOCH[A-Z]+|FUNCNAME|LINENO|OLDPWD|OPTARG|OPTIND|PIPESTATUS|PWD|RANDOM|REPLY|SECONDS|SRANDOM|_)$`,
)

// clean drops the settings that do not belong in taito.yaml and makes
// project paths relative.
func (m *migrator) clean(environment string, run LegacyRun) map[string]string {
	kept := map[string]string{}

	for _, name := range run.Unset {
		if bashState.MatchString(name) {
			continue
		}

		m.note(
			NoteReview,
			name,
			"taito-config.sh unsets this setting of the user configuration",
			environment,
		)
	}

	if line, _, _ := strings.Cut(strings.TrimSpace(run.Stderr), "\n"); line != "" {
		m.note(NoteReview, LegacyConfigName, "printed output, starting with: "+line, environment)
	}

	for _, name := range slices.Sorted(maps.Keys(run.Variables)) {
		value := run.Variables[name]

		switch {
		case name == "taito_env":
			// The Bash version runs some environments with the settings of another, such as
			// pr-123 as dev: legacy.environment exports it.
			if value != environment && ValidName(value) {
				kept[name] = value
			}
		case slices.Contains(hostSettings, name):
			m.note(NoteDropped, name, "describes the host, not the project", environment)
		case bashState.MatchString(name) || name == "taito_environments":
		case !LegacyVariable(name) && !slices.Contains([]string{"taito_project", "taito_organization", "taito_plugins", "taito_version"}, name):
			m.note(
				NoteDropped,
				name,
				"not plugin settings (local variables or invocation state)",
				environment,
			)
		case name == defaultPassword && !secretValue(value) && literalSetting(run.Sources, name, value):
			m.noteWith(
				noteDetail{
					summary: "Kept " + m.keptWhere() + " for every environment, and committed with taito.yaml: " +
						"make sure that it is not a real password.",
					guide: guideDefaultPassword,
				},
				NoteReview,
				name,
				"kept "+m.keptWhere()+" so it applies to every environment: it is the default "+
					"password of local services and generated local secrets, which the Compose files read. "+
					"taito-config.sh sets it to a literal, and taito.yaml is committed, so it must never be a real password",
				environment,
			)

			if value, ok := m.portable(name, value, environment); ok {
				kept[name] = value
			}
		case credentialSetting(name):
			m.note(
				NoteDropped,
				name,
				"credential setting; keep the value in a secret store",
				environment,
			)
		case secretValue(value):
			m.note(
				NoteDropped,
				name,
				"the value looks like a secret; keep it in a secret store",
				environment,
			)
		default:
			if value, ok := m.portable(name, value, environment); ok {
				kept[name] = value
			}
		}
	}

	return kept
}

// defaultPassword is the password of the local databases and services of
// Bash projects, such as secret1234: not a credential, but a default that
// Compose files read.
const defaultPassword = "taito_default_password"

// literalSetting tells whether a sourced file sets name to value as a
// literal, so that the value is in the project files already.
func literalSetting(sources []string, name, value string) bool {
	return slices.ContainsFunc(sources, func(file string) bool {
		literal, found, err := LegacySetting(file, name)
		return err == nil && found && literal == value
	})
}

// configSettings are read by the migration itself or by the runtime
// before plugins run.
var configSettings = []string{
	"taito_project",
	"taito_organization",
	"taito_plugins",
	"taito_version",
	"taito_extensions",
	"taito_environments",
	"taito_env",
}

// prune drops the settings that nothing outside the sourced configuration
// reads (neither a plugin, the runtime nor another project file), and those
// that are empty in every environment, which plugins read as unset, unless
// a plugin tells empty from unset or a project file refers to them.
func (m *migrator) prune(kept map[string]map[string]string) {
	if m.references == nil {
		return
	}

	readers := legacyReaders()
	empty := map[string]bool{}
	m.referenced = map[string][]string{}

	for _, variables := range kept {
		for name, value := range variables {
			if _, seen := empty[name]; !seen || value != "" {
				empty[name] = value == ""
			}
		}
	}

	for _, name := range slices.Sorted(maps.Keys(empty)) {
		referenced := m.references.has(name)

		switch {
		case slices.Contains(configSettings, name):
			continue
		case referenced && !readers.read(name):
			file := m.references.file(name)
			m.referenced[file] = append(m.referenced[file], name)

			continue
		case !referenced && !readers.read(name):
			m.internal = append(m.internal, name)
		case !referenced && empty[name] && !readers.readsSet(name):
			m.empty = append(m.empty, name)
		default:
			continue
		}

		for _, variables := range kept {
			delete(variables, name)
		}
	}
}

const relativeNote = "made relative to the project directory; check that the plugins that read it run there"

// portable makes a value relative to the project, and rejects values
// that depend on the location of the project or the home directory.
func (m *migrator) portable(name, value, environment string) (string, bool) {
	switch {
	case value == m.directory:
		m.note(NoteReview, name, relativeNote, environment)

		return ".", true
	case strings.HasPrefix(value, m.directory+string(filepath.Separator)):
		m.note(NoteReview, name, relativeNote, environment)

		return strings.TrimPrefix(value, m.directory+string(filepath.Separator)), true
	case strings.Contains(value, m.directory):
		m.note(
			NoteDropped,
			name,
			"the value contains the project path; rewrite it relative to the project",
			environment,
		)

		return "", false
	case len(m.home) > 1 && strings.Contains(value, m.home):
		m.note(
			NoteDropped,
			name,
			"the value contains the home directory; set it in ~/.taito/taito-config.sh instead",
			environment,
		)

		return "", false
	}

	return value, true
}

var secretPatterns = regexp.MustCompile(
	`-----BEGIN [A-Z ]*PRIVATE KEY-----|\b(?:AKIA|ASIA)[0-9A-Z]{16}\b|\b(?:ghp|gho|ghs|ghu)_[0-9A-Za-z]{30,}|` +
		`github_pat_[0-9A-Za-z_]{30,}|glpat-[0-9A-Za-z_-]{20,}|xox[abposr]-[0-9A-Za-z-]{10,}|\b[rs]k_live_[0-9A-Za-z]{10,}|` +
		`\bAIza[0-9A-Za-z_-]{35}\b|hooks\.slack\.com/services/|\beyJ[0-9A-Za-z_-]{10,}\.[0-9A-Za-z_-]{10,}\.|://[^/\s:@]+:[^/\s@]+@`,
)

var randomToken = regexp.MustCompile(`^[0-9A-Za-z+=_-]{32,}$`)

// secretValue recognizes values that look like credentials: keys and
// tokens with a known form, URLs with a password, and long random tokens.
func secretValue(value string) bool {
	if secretPatterns.MatchString(value) {
		return true
	}

	return randomToken.MatchString(value) && strings.ContainsAny(value, "0123456789") &&
		strings.ContainsAny(
			value,
			"abcdefghijklmnopqrstuvwxyz",
		) && strings.ContainsAny(value, "ABCDEFGHIJKLMNOPQRSTUVWXYZ")
}

// extensionPlugins finds the version 2 plugins of the local extensions
// that the environments enable.
func (m *migrator) extensionPlugins(runs map[string]LegacyRun) map[string]string {
	plugins := map[string]string{}
	seen := map[string]bool{}

	for _, environment := range slices.Sorted(maps.Keys(runs)) {
		for _, spec := range strings.Fields(runs[environment].Variables["taito_extensions"]) {
			if seen[spec] {
				continue
			}

			seen[spec] = true
			relative, err := filepath.Rel(
				m.directory,
				extension.Directory(spec, m.home, m.directory),
			)

			if strings.HasPrefix(spec, "git@") || strings.HasSuffix(spec, "gz") || err != nil ||
				!filepath.IsLocal(relative) {
				m.note(
					NoteReview,
					spec,
					"the extension is outside the project; list its version 2 plugins under plugins: as pinned remote sources",
					"",
				)

				continue
			}

			found, err := extension.Inspect(filepath.Join(m.directory, relative))

			if err != nil {
				m.note(NoteReview, spec, err.Error(), "")
				continue
			}

			for _, plugin := range found {
				if m.provided == nil {
					m.provided = map[string]bool{}
				}

				m.provided[plugin.Name] = true

				switch {
				case plugin.Manifest == "":
				case plugin.Legacy():
					m.note(
						NoteReview,
						plugin.Name,
						"the plugin has both a manifest and legacy handler files; it stays in legacy.plugins",
						"",
					)
				default:
					if manifest, err := extension.ReadManifest(
						plugin.Manifest,
					); err == nil &&
						len(manifest.RequiredSettings()) > 0 {
						m.note(
							NoteReview,
							plugin.Name,
							fmt.Sprintf(
								"the plugin requires settings %s; add it under plugins: with path: and settings:",
								strings.Join(manifest.RequiredSettings(), ", "),
							),
							"",
						)

						continue
					}

					plugins[plugin.Name] = filepath.ToSlash(
						filepath.Join(relative, plugin.Name, extension.ManifestName),
					)
				}
			}
		}
	}

	return plugins
}

// document converts the settings of an environment to taito.yaml
// sections. converted collects the environments of the plugins that move
// from legacy.plugins to plugins:.
func (m *migrator) document(
	environment string,
	kept map[string]string,
	converted map[string][]string,
) map[string]any {
	variables := maps.Clone(kept)
	document := map[string]any{}
	legacy := map[string]any{}

	take := func(name string) string {
		value := variables[name]
		delete(variables, name)

		return value
	}

	if project := take("taito_project"); ValidName(project) {
		legacy["project"] = project
	} else if project != "" {
		m.note(NoteDropped, "taito_project", "invalid project name", environment)
	}

	if organization := take("taito_organization"); organization != "" {
		legacy["organization"] = organization
	}

	if env := take("taito_env"); env != "" && !m.cleanMode {
		legacy["environment"] = env

		m.note(
			NoteMapped,
			"legacy.environment",
			"from taito_env, which taito-config.sh sets to "+env,
			environment,
		)
	}

	if version := take("taito_version"); version != "" && version != "1" {
		m.note(
			NoteReview,
			"taito_version",
			"taito.yaml is version 1; review the differences of version "+version,
			environment,
		)
	}

	var plugins []any

	for _, plugin := range strings.Fields(take("taito_plugins")) {
		name, qualifier, _ := strings.Cut(plugin, ":")

		switch path := m.plugins[name]; {
		case !legacyPlugin.MatchString(plugin):
			m.note(NoteDropped, plugin, "unsupported legacy plugin entry", environment)
		case path != "" && qualifier == "":
			converted[path] = append(converted[path], environment)
		case path != "":
			m.note(
				NoteReview,
				plugin,
				"the qualifier of this version 2 plugin cannot be converted; it stays in legacy.plugins",
				environment,
			)

			plugins = append(plugins, plugin)
		case slices.Contains(extension.PluginsWithoutSteps, name) && !m.provided[name]:
			m.note(
				NoteReview,
				plugin,
				"Taito CLI (Bash) had no implementation of this plugin, so it does nothing; "+
					"it stays in legacy.plugins, remove it there",
				environment,
			)

			plugins = append(plugins, plugin)
		default:
			plugins = append(plugins, plugin)
		}
	}

	if len(plugins) > 0 {
		legacy["plugins"] = plugins
	}

	if variables["taito_type"] == "zone" && !m.noZone {
		zone := zoneFromVariables(variables)

		if err := zone.validate(); err != nil {
			m.note(NoteReview, "zone", err.Error(), environment)
		}

		document["zone"] = section(
			compact(map[string]any{"name": zone.Name, "provider": zone.Provider,
				"region": zone.Region, "location": zone.Location, "stateBucket": zone.StateBucket}),
		)

		m.note(
			NoteMapped,
			"zone",
			"from taito_type, taito_zone, taito_provider, taito_provider_region, taito_provider_zone and taito_state_bucket",
			environment,
		)
	}

	if cloudRun := m.cloudRun(environment, variables, plugins); cloudRun != nil {
		document["cloudRun"] = cloudRun
	}

	secrets := m.secrets(environment, kept, plugins)

	if len(secrets.sections) > 0 {
		document["secrets"] = secrets.sections
	}

	if databases := m.databases(
		environment, variables, kept, plugins, secrets,
	); len(databases) > 0 {
		document["databases"] = databases
	}

	if links := m.links(environment, variables); len(links) > 0 {
		document["links"] = links
	}

	if !m.cleanMode && variables["taito_namespace"] != "" &&
		(variables["kubernetes_name"] != "" || hasPlugin(plugins, "kubectl") || hasPlugin(plugins, "helm")) {
		m.kubernetes = true
		m.noteWith(
			noteDetail{
				summary: "taito_namespace stays in legacy.variables. To use an existing kube context, " +
					"add kubernetes.context and kubernetes.namespace.",
				guide: guideSections,
			},
			NoteReview,
			"kubernetes",
			"taito_namespace stays in legacy.variables, so Taito keeps creating the kube context named after it. "+
				"To use an existing context with the Go handlers, add kubernetes.context and kubernetes.namespace",
			environment,
		)
	}

	if m.cleanMode {
		m.cleanDocument(environment, document, variables, pluginList(kept))

		return document
	}

	if len(variables) > 0 {
		values := make(map[string]any, len(variables))

		for name, value := range variables {
			values[name] = m.tidyList(name, value)
		}

		legacy["variables"] = values
	}

	document["legacy"] = legacy

	return document
}

func hasPlugin(plugins []any, name string) bool {
	return slices.ContainsFunc(plugins, func(plugin any) bool {
		base, _, _ := strings.Cut(plugin.(string), ":")
		return base == name
	})
}

// migratedName returns legacy.project of the base settings for the name of
// taito.yaml, or an empty string when an environment overrides it, as no
// environment can set name.
func migratedName(base map[string]any, overrides map[string]any) string {
	project := func(document any) (string, bool) {
		settings, _ := document.(map[string]any)
		legacy, _ := settings["legacy"].(map[string]any)
		value, found := legacy["project"]
		name, _ := value.(string)

		return name, found
	}

	name, _ := project(base)

	for _, override := range overrides {
		if _, changed := project(override); changed {
			return ""
		}
	}

	return name
}

// compact leaves out empty strings and zero numbers.
func compact(fields map[string]any) map[string]any {
	maps.DeleteFunc(fields, func(_ string, value any) bool { return value == "" || value == 0 })
	return fields
}

// cloudRun converts the settings of the gcp-run plugin, which the
// cloudRun section exports.
func (m *migrator) cloudRun(
	environment string,
	variables map[string]string,
	plugins []any,
) section {
	if !hasPlugin(plugins, "gcp-run") || variables["taito_type"] == "zone" {
		return nil
	}

	project, region := variables["taito_zone"], variables["taito_provider_region"]
	targets := map[string]any{}

	for name, value := range variables {
		if target, found := strings.CutPrefix(name, "gcp_run_service_"); found {
			targets[target] = value
		}
	}

	if !ValidName(project) || !ValidName(region) ||
		cmp.Or(variables["taito_resource_namespace_id"], project) != project ||
		slices.ContainsFunc(
			slices.Collect(maps.Keys(targets)),
			func(target string) bool { return !ValidName(target) || !ValidName(targets[target].(string)) },
		) {
		m.note(
			NoteReview,
			"cloudRun",
			"taito_zone, taito_resource_namespace_id, taito_provider_region and gcp_run_service_* "+
				"cannot form a cloudRun section; they stay in legacy.variables",
			environment,
		)

		return nil
	}

	for _, name := range []string{"taito_zone", "taito_provider_region", "taito_resource_namespace_id"} {
		delete(variables, name)
	}

	for target := range targets {
		delete(variables, CloudRunServiceVariable(target))
	}

	m.note(
		NoteMapped,
		"cloudRun",
		"from taito_zone, taito_provider_region and gcp_run_service_*",
		environment,
	)

	return section(
		compact(
			map[string]any{
				"project": project,
				"region":  region,
				"targets": map[string]any(compact(targets)),
			},
		),
	)
}

// databases converts the databases of taito_databases, if every one of
// them can be converted and the section exports the same db_ALIAS_
// settings as taito-config.sh: the section replaces taito_databases.
// settings are all the settings of the environment, and plugins its
// legacy plugins, which tell whether the Bash version starts the Cloud SQL proxy.
func (m *migrator) databases(
	environment string,
	variables, settings map[string]string,
	plugins []any,
	secrets secretMapping,
) map[string]any {
	aliases := strings.Fields(variables["taito_databases"])
	databases := map[string]Database{}

	for _, alias := range aliases {
		database, problem := databaseSection(alias, variables)

		if problem != "" {
			m.note(
				NoteKept,
				"databases",
				fmt.Sprintf("databases.%s: %s", alias, problem),
				environment,
			)

			return nil
		}

		if proxy := m.cloudSQL(environment, alias, settings, plugins); proxy != nil {
			database.Proxy = &DatabaseProxy{CloudSQL: proxy}
		}

		m.kubernetesProxy(environment, alias, &database, settings, plugins)
		m.databaseTLS(environment, alias, &database, settings, secrets)
		m.databaseLocale(environment, alias, &database, settings)

		// The sqitch-db plugin ran Sqitch in the directory named like the
		// database, when it had a sqitch.conf.
		if pluginEnabled(plugins, "sqitch-db", environment) && m.directory != "" {
			if _, err := os.Stat(filepath.Join(m.directory, alias, "sqitch.conf")); err == nil {
				database.MigrationsDirectory = alias
			}
		}

		databases[alias] = database
	}

	exported, err := Effective{Databases: databases}.bashVariables(nil)

	if err != nil || len(databases) == 0 {
		return nil
	}

	delete(exported, "taito_version")
	delete(exported, "taito_plugins")

	for _, name := range slices.Sorted(maps.Keys(exported)) {
		value, found := variables[name]

		if name == "taito_databases" &&
			slices.Equal(strings.Fields(value), strings.Fields(exported[name])) ||
			found && value == exported[name] {
			continue
		}

		problem := fmt.Sprintf(
			"the section would set %s to %q, which taito-config.sh sets to %q",
			name,
			exported[name],
			value,
		)

		if !found {
			problem = fmt.Sprintf(
				"the section would also export %s, which taito-config.sh leaves unset",
				name,
			)
		}

		m.note(NoteKept, "databases", problem, environment)

		return nil
	}

	m.passwordSecrets(environment, databases, settings, secrets)

	sections := map[string]any{}

	for alias, database := range databases {
		sections[alias] = databaseYAML(database)

		m.note(
			NoteMapped,
			"databases."+alias,
			"from taito_databases and the db_"+alias+"_ settings that are set",
			environment,
		)
	}

	for name := range exported {
		delete(variables, name)
	}

	return sections
}

// cloudSQL returns the Cloud SQL proxy that the gcp plugin of the Bash version starts
// for a database: the plugin is enabled in the environment, the provider
// is gcp, neither gcp_db_proxy_enabled nor the Kubernetes proxy turns it
// off, the database is not a container and it has an instance. It replaces
// a local proxy, whose db_ALIAS_external_port then stays in
// legacy.variables.
func (m *migrator) cloudSQL(
	environment, alias string,
	settings map[string]string,
	plugins []any,
) *CloudSQLProxy {
	instance := settings["db_"+alias+"_instance"]

	if environment == "local" || settings["taito_provider"] != "gcp" ||
		!pluginEnabled(plugins, "gcp", environment) ||
		settings["gcp_db_proxy_enabled"] == "false" ||
		settings["kubernetes_db_proxy_enabled"] == "true" ||
		slices.Contains(strings.Fields(settings["taito_containers"]), alias) ||
		instance == "" {
		return nil
	}

	proxy := &CloudSQLProxy{
		Project:  settings["taito_zone"],
		Region:   settings["taito_provider_region"],
		Instance: instance,
	}

	if !ValidName(proxy.Project) || !ValidName(proxy.Region) || !ValidName(proxy.Instance) {
		m.note(
			NoteReview,
			"databases."+alias,
			"taito_zone, taito_provider_region and db_"+alias+"_instance "+
				"are not valid names for a Cloud SQL proxy; add proxy.cloudSQL by hand",
			environment,
		)

		return nil
	}

	m.noteWith(
		noteDetail{summary: "from taito_zone, taito_provider_region and db_" + alias + "_instance"},
		NoteMapped,
		"databases."+alias+".proxy.cloudSQL",
		"from taito_zone, taito_provider_region and db_"+alias+
			"_instance, as the gcp plugin starts the Cloud SQL proxy",
		environment,
	)

	return proxy
}

// pluginEnabled tells whether a legacy plugin applies to environment: the
// plugin has no qualifier, names the environment, or excludes another one.
func pluginEnabled(plugins []any, name, environment string) bool {
	return slices.ContainsFunc(plugins, func(plugin any) bool {
		spec, _ := plugin.(string)
		base, qualifier, _ := strings.Cut(spec, ":")

		return base == name && (qualifier == "" || qualifier == environment ||
			strings.HasPrefix(qualifier, "-") && qualifier != "-"+environment)
	})
}

// databaseSection converts the db_ALIAS_ settings of a database. Empty
// settings stay in legacy.variables, because the section leaves out empty
// fields.
func databaseSection(alias string, variables map[string]string) (Database, string) {
	value := func(field string) string { return variables["db_"+alias+"_"+field] }
	dialects := map[string]string{"pg": "postgres", "postgres": "postgres", "mysql": "mysql"}
	ports := map[string]int{}

	for _, name := range []string{"port", "external_port"} {
		port, err := strconv.Atoi(cmp.Or(value(name), "0"))

		if err != nil || port < 0 || port > 65535 {
			return Database{}, "the ports are not TCP ports"
		}

		ports[name] = port
	}

	switch {
	case !ValidName(alias) || !LegacyVariable("db_"+alias+"_name"):
		return Database{}, "the alias cannot be a database name of taito.yaml"
	case dialects[value("type")] == "":
		return Database{}, fmt.Sprintf("db_%s_type %q is not pg or mysql", alias, value("type"))
	case strings.TrimSpace(value("host")) == "" || strings.TrimSpace(value("name")) == "":
		return Database{}, "host and name are required"
	}

	database := Database{
		Dialect: dialects[value("type")],
		Host:    value("host"),
		Port:    ports["port"],
		Name:    value("name"),
	}

	for name, field := range databaseText {
		*field(&database) = value(name)
	}

	for name, field := range databaseFlags {
		if flag, err := strconv.ParseBool(
			value(name),
		); err == nil &&
			strconv.FormatBool(flag) == value(name) {
			*field(&database) = &flag
		}
	}

	if user := value("default_username"); user != database.User {
		database.Roles.Default.User = user
	}

	if ports["external_port"] != 0 {
		database.Proxy = &DatabaseProxy{Local: &LocalProxy{Port: ports["external_port"]}}
	}

	return database, ""
}

// databaseYAML is the databases section of a database.
func databaseYAML(database Database) map[string]any {
	var fields map[string]any

	if data, err := yaml.Marshal(database); err == nil {
		_ = yaml.Unmarshal(data, &fields)
	}

	return fields
}

// links converts link_urls when every entry is a link of taito.yaml and
// no project file reads it, because the links export it in another layout:
// an entry a line, in name order.
func (m *migrator) links(environment string, variables map[string]string) map[string]any {
	text, found := variables["link_urls"]

	if !found {
		return nil
	}

	links, problem := convertLinks(text)

	if problem == "" && m.references != nil && !m.cleanMode {
		if file := m.references.file("link_urls"); file != "" {
			problem = file + " reads it"

			if m.references.untracked[file] {
				problem = m.references.describe(file) + ", reads it"
			}
		}
	}

	if problem != "" {
		if strings.TrimSpace(text) != "" {
			m.note(NoteKept, "link_urls", "not converted to links: "+problem, environment)
		}

		return nil
	}

	delete(variables, "link_urls")
	m.note(NoteMapped, "links", "from link_urls (the help lists them in name order)", environment)

	document := make(map[string]any, len(links))

	for name, link := range links {
		var fields map[string]any

		if data, err := yaml.Marshal(link); err == nil {
			_ = yaml.Unmarshal(data, &fields)
		}

		document[name] = fields
	}

	return document
}

// linkPlaceholder is the (:ENV) or ([:ENV]) of a link_urls description,
// which the Bash version prints as is. The envSuffix of the link, from the NAME[:ENV]
// or NAME:ENV of the entry, still tells that the link takes an environment.
var linkPlaceholder = regexp.MustCompile(`\s*\(\[?:ENV\]?\)`)

// convertLinks converts link_urls to links without the placeholders of
// their descriptions.
func convertLinks(text string) (map[string]Link, string) {
	links, problem := linksFromURLs(text)

	for name, link := range links {
		link.Description = strings.TrimSpace(linkPlaceholder.ReplaceAllString(link.Description, ""))
		links[name] = link
	}

	return links, problem
}

// sameLinkURLs tells whether the link_urls that the links export match
// those of taito-config.sh, but for the placeholders of the descriptions.
func sameLinkURLs(exported, original string) bool {
	if SameLinkURLs(exported, original) {
		return true
	}

	links, problem := convertLinks(original)

	return problem == "" && SameLinkURLs(exported, linkURLs(links))
}

// commentProxies explains the proxy.cloudSQL: null of an environment, such
// as local, that does not start the Cloud SQL proxy of the base
// configuration: without it, the environment would inherit the proxy.
func commentProxies(root *yaml.Node) {
	for _, environment := range mappingValues(mappingValue(root, "environments")) {
		for _, database := range mappingValues(mappingValue(environment, "databases")) {
			proxy := mappingValue(database, "proxy")

			if cloudSQL := mappingValue(
				proxy,
				"cloudSQL",
			); cloudSQL != nil &&
				cloudSQL.Tag == "!!null" {
				cloudSQL.LineComment = "# turns off the Cloud SQL proxy of the base configuration"

				if mappingValue(proxy, "local") != nil {
					cloudSQL.LineComment += "; connections use proxy.local"
				}
			}
		}
	}
}

// remoteSections are the sections that reach a remote provider and that
// environments.local turns off when the base configuration is that of a
// remote environment. images and secrets are not among them: image bake is
// local, and local has its own file entries for the secrets of the Bash version.
var remoteSections = []string{"cloudRun", "deployments", "kubernetes"}

// offLocal sets the remote sections that local does not override to null,
// other than kubernetes when the kubectl or helm plugin of the Bash version applies to
// local: then local uses Kubernetes, which the user configures for it.
// variables are the settings of local.
func (m *migrator) offLocal(local map[string]any, variables map[string]string) {
	var plugins []any

	for _, plugin := range strings.Fields(variables["taito_plugins"]) {
		plugins = append(plugins, plugin)
	}

	m.localKubernetes = pluginEnabled(plugins, "kubectl", LocalEnvironment) ||
		pluginEnabled(plugins, "helm", LocalEnvironment)

	for _, name := range remoteSections {
		value, found := local[name]

		switch {
		case found && value != nil:
		case name == "kubernetes" && m.localKubernetes:
		default:
			local[name] = nil
			m.localOff = append(m.localOff, name)
		}
	}
}

// commentRemoteSections explains the nulls of the remote sections under
// environments.local.
func commentRemoteSections(root *yaml.Node) {
	local := mappingValue(mappingValue(root, "environments"), LocalEnvironment)

	for _, name := range remoteSections {
		if value := mappingValue(local, name); value != nil && value.Tag == "!!null" {
			value.LineComment = "# local does not use the base " + name + "; replace null with local settings to run it locally"
		}
	}
}

// mappingValue returns the value of key in a mapping node, or nil.
func mappingValue(node *yaml.Node, key string) *yaml.Node {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}

	for index := 0; index+1 < len(node.Content); index += 2 {
		if node.Content[index].Value == key {
			return node.Content[index+1]
		}
	}

	return nil
}

// mappingValues returns the values of a mapping node.
func mappingValues(node *yaml.Node) []*yaml.Node {
	var values []*yaml.Node

	if node != nil && node.Kind == yaml.MappingNode {
		for index := 1; index < len(node.Content); index += 2 {
			values = append(values, node.Content[index])
		}
	}

	return values
}

// pluginEntries lists the converted plugins in plugins:, limited to the
// environments that enable them.
func (m *migrator) pluginEntries(converted map[string][]string, environments []string) []any {
	var entries []any

	for _, path := range slices.Sorted(maps.Keys(converted)) {
		enabled := slices.Compact(slices.Sorted(slices.Values(converted[path])))
		m.note(NoteMapped, "plugins", path+" (version 2 extension plugin)", "")

		if slices.Equal(enabled, environments) {
			entries = append(entries, path)
		} else {
			entries = append(entries, map[string]any{"path": path, "environments": enabled})
		}
	}

	return entries
}

// difference returns the override that turns base into document; null
// removes a setting.
func difference(document, base map[string]any) map[string]any {
	override := map[string]any{}

	for key, value := range document {
		baseValue, found := base[key]
		child, nested := value.(map[string]any)
		baseChild, baseNested := baseValue.(map[string]any)

		switch {
		case !found:
			override[key] = value
		case nested && baseNested:
			if changes := difference(child, baseChild); len(changes) > 0 {
				override[key] = changes
			}
		case !reflect.DeepEqual(value, baseValue):
			override[key] = replacement(value, baseValue)
		}
	}

	for key := range base {
		if _, found := document[key]; !found {
			override[key] = nil
		}
	}

	return override
}

// replacement returns the override that replaces base with value as a
// whole, such as a section. The loader deep-merges mappings, so the keys
// of base that value lacks, at any depth, are set to null to remove them.
func replacement(value, base any) any {
	fields, isMapping := mapping(value)
	baseFields, baseMapping := mapping(base)

	if !isMapping || !baseMapping {
		return value
	}

	override := make(map[string]any, len(fields))

	for key, field := range fields {
		override[key] = replacement(field, baseFields[key])
	}

	for key := range baseFields {
		if _, found := fields[key]; !found {
			override[key] = nil
		}
	}

	if _, isSection := value.(section); isSection {
		return section(override)
	}

	return override
}

// mapping returns value as a map if it is a section or a map.
func mapping(value any) (map[string]any, bool) {
	switch fields := value.(type) {
	case section:
		return fields, true
	case map[string]any:
		return fields, true
	default:
		return nil, false
	}
}

// verify loads the converted configuration and compares the settings that
// it exports for each environment with those of taito-config.sh. It
// returns why the configuration does not load, and the patterns whose
// samples, by name in samples, get other settings than taito-config.sh
// gives them, with the reason.
func (m *migrator) verify(
	data []byte,
	kept, samples map[string]map[string]string,
	converted map[string][]string,
) (map[string]string, error) {
	rejected := map[string]string{}
	file, err := parse(filepath.Join(m.directory, ConfigName), data, LoadOptions{draft: true})

	if err != nil {
		return rejected, err
	}

	if err := file.Validate(); err != nil {
		return rejected, err
	}

	if m.cleanMode {
		return rejected, nil
	}

	removed := map[string][]string{}

	for path, environments := range converted {
		name := filepath.Base(filepath.Dir(path))

		for _, environment := range environments {
			removed[environment] = append(removed[environment], name)
		}
	}

	exports := func(environment string) (map[string]string, error) {
		config, err := file.Resolve(environment)

		if err != nil {
			return nil, err
		}

		return config.bashVariables(file.Environments())
	}

	for _, environment := range file.Environments() {
		exported, err := exports(environment)

		if err != nil {
			return rejected, err
		}

		if listed := strings.Fields(
			exported["taito_environments"],
		); len(m.listed) > 0 &&
			!slices.Equal(listed, m.listed) {
			m.note(
				NoteReview,
				"taito_environments",
				fmt.Sprintf("taito.yaml exports %q instead of %q",
					strings.Join(listed, " "), strings.Join(m.listed, " ")),
				environment,
			)
		}

		for _, found := range exportProblems(exported, kept[environment], removed[environment], m.tidied) {
			m.note(NoteReview, found[0], found[1], environment)
		}
	}

	for _, sample := range m.candidates() {
		for _, name := range sample.names() {
			exported, err := exports(name)

			if err != nil {
				first, _, _ := strings.Cut(err.Error(), "\n")
				rejected[sample.pattern] = name + " does not resolve: " + first

				break
			}

			if found := exportProblems(
				exported, samples[name], removed[sample.pattern], m.tidied,
			); len(found) > 0 {
				names := make([]string, len(found))

				for index, problem := range found {
					names[index] = problem[0]
				}

				rejected[sample.pattern] = "taito.yaml would export other settings than taito-config.sh for " + name + ": " +
					strings.Join(
						slices.Compact(names),
						", ",
					)

				break
			}
		}
	}

	return rejected, nil
}

// exportProblems compares the settings that taito.yaml exports for an
// environment with want, those of taito-config.sh, and returns each that
// differs with the problem. removed are the plugins that moved from
// legacy.plugins to plugins, and tidied tells which word lists the
// migration wrote without the layout of taito-config.sh: they need only
// split into the same words.
func exportProblems(
	exported, want map[string]string,
	removed []string,
	tidied func(string) bool,
) [][2]string {
	var problems [][2]string

	lists := []string{"taito_plugins", "taito_databases"}

	for _, name := range slices.Sorted(maps.Keys(want)) {
		value, found := exported[name]

		switch {
		case name == "taito_plugins":
			plugins := slices.DeleteFunc(
				strings.Fields(want[name]),
				func(plugin string) bool { return slices.Contains(removed, plugin) },
			)

			if !slices.Equal(plugins, strings.Fields(value)) {
				problems = append(
					problems,
					[2]string{name, "taito.yaml exports a different plugin list"},
				)
			}
		case (slices.Contains(lists, name) || tidied(name) && found) && slices.Equal(strings.Fields(want[name]), strings.Fields(value)):
		case !found && want[name] == "":
		case !found:
			problems = append(problems, [2]string{name, "taito.yaml does not export this setting"})
		case name == "link_urls" && sameLinkURLs(value, want[name]):
		case value != want[name]:
			problems = append(
				problems,
				[2]string{name, "taito.yaml exports a different value than taito-config.sh"},
			)
		}
	}

	for _, name := range slices.Sorted(maps.Keys(exported)) {
		if _, found := want[name]; !found &&
			!slices.Contains(
				[]string{"taito_version", "taito_environments", "taito_plugins"},
				name,
			) {
			problems = append(
				problems,
				[2]string{
					name,
					"taito.yaml also exports this setting, which taito-config.sh leaves unset",
				},
			)
		}
	}

	return problems
}

// MigrationGuide is the migration guide, which the notes of a migration
// and the report of config migrate link to by the anchors of its
// sections.
const MigrationGuide = "https://taitounited.github.io/taito-go/legacy/migrate/"

// The sections of the migration guide that notes link to.
const (
	// guidePhase is the phase that adds the sections that the Go commands
	// read.
	guidePhase           = MigrationGuide + "#add-the-other-sections-by-hand"
	guideEnvironments    = MigrationGuide + "#the-environments-note"
	guideNamedEnvs       = MigrationGuide + "#environments-set-up-by-name"
	guideTemplate        = MigrationGuide + "#patterns-of-the-project-template"
	guideUnlisted        = MigrationGuide + "#environments-that-are-not-listed"
	guideSections        = MigrationGuide + "#add-the-other-sections-by-hand"
	guideSecrets         = MigrationGuide + "#the-secrets-section"
	guideCompose         = MigrationGuide + "#the-compose-section"
	guideDefaultPassword = MigrationGuide + "#the-taito_default_password-note"
)

// guideComposeVariables is the guide to the variables that the compose
// commands give Docker Compose in a project with a legacy section.
const guideComposeVariables = "https://taitounited.github.io/taito-go/providers/docker-compose/#give-compose-its-variables"

// noteSections lists the sections that the Go commands read and that the
// migration does not write, from the plugins that some environment enables
// and the settings, and returns the drafts of images and deployments as
// comments for the end of taito.yaml. base is the environment of the base
// configuration.
func (m *migrator) noteSections(kept map[string]map[string]string, base string) string {
	plugins := map[string]bool{}
	secrets := false

	for environment, variables := range kept {
		for _, spec := range strings.Fields(variables["taito_plugins"]) {
			if name, _, _ := strings.Cut(spec, ":"); pluginEnabled([]any{spec}, name, environment) {
				plugins[name] = true
			}
		}

		secrets = secrets || strings.TrimSpace(variables["taito_secrets"]) != ""
	}

	_, err := os.Stat(filepath.Join(m.directory, "docker-bake.hcl"))
	bake := err == nil

	var sections []string

	if plugins["docker-compose"] && !m.composeWritten {
		sections = append(
			sections,
			"compose (docker-compose plugin; the Go compose commands run in local, or on a server in an "+
				"environment that sets compose.host, and give Docker Compose the legacy.variables of the environment, as the Bash version did: "+
				guideComposeVariables+")",
		)
	}

	scaffold := sectionScaffold(m.directory, kept[base], plugins)
	drafted := func(section string) string {
		if strings.Contains(scaffold, "\n# "+section+":\n") {
			return "; drafted as comments at the end of taito.yaml"
		}

		return ""
	}

	if plugins["docker"] || bake {
		sections = append(
			sections,
			"images (docker plugin or docker-bake.hcl"+drafted("images")+")",
		)
	}

	if plugins["terraform"] || plugins["helm"] {
		sections = append(
			sections,
			"deployments (terraform or helm plugin"+drafted("deployments")+")",
		)
	}

	// The migration maps the secrets whose store it can tell; see the
	// secrets notes for the rest.
	if m.unmappedSecrets ||
		!secrets &&
			slices.ContainsFunc(
				slices.Collect(maps.Keys(plugins)),
				func(name string) bool { return strings.HasSuffix(name, "-secrets") },
			) {
		sections = append(
			sections,
			"secrets (see the secrets notes; the password settings of the databases refer to them)",
		)
	}

	if m.kubernetes {
		sections = append(sections, "kubernetes (see the kubernetes note)")
	}

	if len(sections) == 0 {
		return scaffold
	}

	inherits := ""

	if base != LocalEnvironment {
		inherits = "local inherits what you add to the base configuration, that of " + base + ", other than the sections that " +
			"environments.local sets to null. A remote secret or database that you add to the base, which " + base + " shares, is one " +
			"that local refuses, even with --env local, so that local never uses those of " + base + ": give local its own under " +
			"environments.local, such as a file entry for a secret. " +
			"A command without --env never reaches a remote provider: it asks for --env instead. "
	}

	m.noteWith(
		noteDetail{summary: sectionsSummary(sections, scaffold, base), guide: guideSections},
		NoteReview,
		"sections",
		"the Go commands read typed sections that the migration does not write; add "+
			strings.Join(sections, ", ")+" by hand. "+inherits+
			"Override under environments.local what local has of its own, such as a local database. See "+guidePhase,
		"",
	)

	return scaffold
}

// sectionsSummary is the sections note in short: the sections to add,
// such as "images (docker plugin)", those that scaffold drafts, and what
// local needs when the base configuration is that of
// another environment.
func sectionsSummary(sections []string, scaffold, base string) string {
	names := make([]string, len(sections))

	for index, entry := range sections {
		names[index], _, _ = strings.Cut(entry, " (")
	}

	summary := "Add " + joinAnd(names) + " by hand"

	var drafted []string

	for _, name := range names {
		if strings.Contains(scaffold, "\n# "+name+":\n") {
			drafted = append(drafted, name)
		}
	}

	if len(drafted) > 0 {
		summary += "; taito.yaml ends with drafts of " + joinAnd(drafted) + " as comments"
	}

	summary += "."

	if base != LocalEnvironment {
		summary += " Give local its own secrets and databases under environments.local."
	}

	return summary
}

// joinAnd lists names as in "a, b and c".
func joinAnd(names []string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}

	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

// prefixes counts names by their first part, such as default_ 12.
func prefixes(names []string) string {
	counts := map[string]int{}

	for _, name := range names {
		prefix, _, _ := strings.Cut(name, "_")
		counts[prefix+"_"]++
	}

	parts := make([]string, 0, len(counts))

	for _, prefix := range slices.Sorted(maps.Keys(counts)) {
		parts = append(parts, fmt.Sprintf("%s %d", prefix, counts[prefix]))
	}

	return strings.Join(parts, ", ")
}

// collect returns the notes in a stable order, with the environments of
// a note left out when it applies to all of them.
func (m *migrator) collect(environments []string) []MigrationNote {
	kinds := []string{NoteMapped, NoteKept, NoteDropped, NoteReview}
	notes := make([]MigrationNote, 0, len(m.notes)+2)

	if len(m.internal) > 0 {
		notes = append(
			notes,
			MigrationNote{
				Kind:    NoteDropped,
				Subject: fmt.Sprintf("%d settings", len(m.internal)),
				Message: "only the sourced configuration reads them (" + prefixes(
					m.internal,
				) + ")",
				Names:   m.internal,
				Summary: "only the sourced configuration reads them",
			},
		)
	}

	if len(m.empty) > 0 {
		notes = append(
			notes,
			MigrationNote{
				Kind:    NoteDropped,
				Subject: fmt.Sprintf("%d settings", len(m.empty)),
				Message: "empty in every environment, which plugins read as unset (" + prefixes(
					m.empty,
				) + ")",
				Names:   m.empty,
				Summary: "empty in every environment, which plugins read as unset",
			},
		)
	}

	for file, names := range m.referenced {
		file = m.references.describe(file)
		note := MigrationNote{
			Kind:    NoteKept,
			Subject: names[0],
			Message: "only project files refer to it, such as " + file,
		}

		if len(names) > 1 {
			note = MigrationNote{Kind: NoteKept, Subject: fmt.Sprintf("%d settings", len(names)),
				Message: "only project files refer to them, such as " + file, Names: names}
		}

		notes = append(notes, note)
	}

	for key, applies := range m.notes {
		// A setting that became a variable is not left out.
		if m.cleanMode && key[0] == NoteDropped && m.needed[key[1]] != "" {
			continue
		}

		detail := m.details[key]
		note := MigrationNote{Kind: key[0], Subject: key[1], Message: key[2],
			Summary: detail.summary, Guide: detail.guide}

		if !applies[""] && len(applies) < len(environments) {
			note.Environments = slices.Sorted(maps.Keys(applies))
		}

		notes = append(notes, note)
	}

	slices.SortFunc(notes, func(a, b MigrationNote) int {
		return cmp.Or(cmp.Compare(slices.Index(kinds, a.Kind), slices.Index(kinds, b.Kind)),
			strings.Compare(a.Subject, b.Subject), strings.Compare(a.Message, b.Message))
	})

	return notes
}

// renderSections encodes sections, the top-level keys of a migrated
// taito.yaml, in sectionOrder, with the comments of the migration.
func renderSections(sections map[string]any) ([]byte, error) {
	root := &yaml.Node{Kind: yaml.MappingNode}

	for _, key := range sectionsInOrder(slices.Collect(maps.Keys(sections))) {
		var node yaml.Node

		if err := node.Encode(sections[key]); err != nil {
			return nil, err
		}

		root.Content = append(root.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: key}, &node)
	}

	storeFirst(mappingValue(root, "secretDefaults"))

	for _, environment := range mappingValues(mappingValue(root, "environments")) {
		orderSections(environment)
		storeFirst(mappingValue(environment, "secretDefaults"))
	}

	commentProxies(root)
	commentRemoteSections(root)

	var data bytes.Buffer

	encoder := yaml.NewEncoder(&data)
	encoder.SetIndent(2)

	if err := errors.Join(encoder.Encode(root), encoder.Close()); err != nil {
		return nil, err
	}

	return data.Bytes(), nil
}

// storeFirst moves the store key of mapping, a secretDefaults section, to
// its top.
func storeFirst(mapping *yaml.Node) {
	if mapping == nil {
		return
	}

	if index := keyIndex(mapping, "store"); index > 0 {
		pair := slices.Clone(mapping.Content[index : index+2])
		mapping.Content = slices.Concat(pair, slices.Delete(mapping.Content, index, index+2))
	}
}

// sectionOrder is the order of the keys of a migrated taito.yaml and of its
// environments: what the project is, then the typed sections in the order
// of the reference, then legacy, whose variables are the long tail of the Bash version
// settings, and environments last.
var sectionOrder = []string{
	"version",
	"name",
	"defaults",
	"zone",
	"variables",
	"plugins",
	"databases",
	"secretDefaults",
	"secrets",
	"images",
	"deployments",
	"cloudRun",
	"kubernetes",
	"compose",
	"tasks",
	"tools",
	"links",
	"branch",
	"promote",
	"agents",
	"legacy",
	"environments",
}

// sectionsInOrder sorts keys by sectionOrder, with the keys that it does
// not list last, by name.
func sectionsInOrder(keys []string) []string {
	rank := func(key string) int {
		if index := slices.Index(sectionOrder, key); index >= 0 {
			return index
		}

		return len(sectionOrder)
	}

	return slices.SortedFunc(slices.Values(keys), func(a, b string) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(a, b))
	})
}

// orderSections puts the keys of mapping, an environment, in
// sectionOrder, after extends and the sections that it turns off with
// null, such as the remote sections of local.
func orderSections(mapping *yaml.Node) {
	if mapping == nil || mapping.Kind != yaml.MappingNode {
		return
	}

	pairs := map[string][2]*yaml.Node{}

	var off, on []string

	for index := 0; index+1 < len(mapping.Content); index += 2 {
		key, value := mapping.Content[index], mapping.Content[index+1]
		pairs[key.Value] = [2]*yaml.Node{key, value}

		if value.Tag == "!!null" && key.Value != "extends" {
			off = append(off, key.Value)
		} else {
			on = append(on, key.Value)
		}
	}

	keys := slices.Concat(sectionsInOrder(off), sectionsInOrder(on))

	if slices.Contains(keys, "extends") {
		keys = append([]string{"extends"}, slices.DeleteFunc(keys, func(key string) bool {
			return key == "extends"
		})...)
	}

	mapping.Content = mapping.Content[:0]

	for _, key := range keys {
		mapping.Content = append(mapping.Content, pairs[key][0], pairs[key][1])
	}
}

// SpaceSections inserts a blank line between the top-level keys of a
// taito.yaml that the yaml encoder wrote, and between the entries of its
// environments section, for readability. Keys that fit on one line each,
// such as version and name, stay together, and a comment right above a key
// stays with it. The encoder writes no blank lines of its own between
// keys, so the document must not have them.
func SpaceSections(data []byte) []byte {
	// The lines of the document in groups: a group starts at a top-level
	// key, or at an entry of environments, with the comments above it.
	var groups [][]string

	environments := false

	for _, line := range strings.SplitAfter(string(data), "\n") {
		top := keyLine(line, 0)

		if top {
			environments = strings.HasPrefix(line, "environments:")
		}

		entry := environments && keyLine(line, 2)

		if (top || entry) && len(groups) > 0 {
			last := groups[len(groups)-1]
			indent := line[:len(line)-len(strings.TrimLeft(line, " "))]
			at := len(last)

			for at > 0 && strings.HasPrefix(last[at-1], indent+"#") {
				at--
			}

			groups[len(groups)-1] = last[:at]
			groups = append(groups, slices.Clone(last[at:]))
		}

		if len(groups) == 0 {
			groups = append(groups, nil)
		}

		groups[len(groups)-1] = append(groups[len(groups)-1], line)
	}

	var spaced strings.Builder

	for index, group := range groups {
		if index > 0 && keyLine(group[0], 0) == keyLine(groups[index-1][0], 0) &&
			(len(group) > 1 || len(groups[index-1]) > 1) {
			spaced.WriteString("\n")
		}

		spaced.WriteString(strings.Join(group, ""))
	}

	return []byte(spaced.String())
}

// keyLine tells whether line is a key of a block mapping indented by
// indent spaces.
func keyLine(line string, indent int) bool {
	rest, found := strings.CutPrefix(line, strings.Repeat(" ", indent))

	return found && rest != "" && !strings.ContainsAny(rest[:1], " #-\n")
}
