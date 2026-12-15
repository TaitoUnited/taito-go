package project

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestDetectEnvironmentLogic(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"taito-config.sh": ". scripts/taito/main.sh\n",
		"scripts/taito/main.sh": `if [[ ${taito_target_env} == "pr-"* ]]; then taito_env=dev; fi
if [[ $taito_env == "dev" ]] || [[ $taito_env == f-* ]]; then :; fi
if [[ $taito_target_env =~ ^preview-[0-9]+$ ]]; then :; fi
case $taito_env in
  prod) ;;
  h-*) ;;
  *) ;;
esac
`,
		"scripts/taito/project.sh":  "[[ ${taito_env} == dev ]] && x=1\n",
		"scripts/taito/env-dev.sh":  "x=1\n",
		"scripts/taito/env-prod.sh": "x=1\n",
		"scripts/taito/env-pr.sh":   "db_database_name_override=x\n",
		"scripts/taito/env-stag.sh": "x=1\n",
		"scripts/other/env-pr.sh":   "x=1\n",
	}

	for name, content := range files {
		file := filepath.Join(root, filepath.FromSlash(name))

		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	directory := realPath(root)
	sources := map[string]bool{}

	for _, name := range []string{"taito-config.sh", "scripts/taito/main.sh", "scripts/taito/project.sh", "scripts/taito/env-dev.sh"} {
		sources[filepath.Join(directory, filepath.FromSlash(name))] = true
	}

	// env-prod.sh is not sourced because only dev was migrated, but prod is
	// an environment of taito_environments.
	logic := detectEnvironmentLogic(directory, sources, []string{"dev", "prod"})

	if !slices.Equal(
		logic.files,
		[]string{"scripts/taito/env-pr.sh", "scripts/taito/env-stag.sh"},
	) ||
		!reflect.DeepEqual(
			logic.tests,
			map[string][]string{"scripts/taito/main.sh": {"f-*", "h-*", "pr-*", "preview-*"}},
		) {
		t.Fatalf("logic %+v", logic)
	}

	if !slices.Equal(
		logic.sources(),
		[]string{"scripts/taito/env-pr.sh", "scripts/taito/env-stag.sh", "scripts/taito/main.sh"},
	) {
		t.Errorf("sources %v", logic.sources())
	}

	if logic := detectEnvironmentLogic(
		directory,
		map[string]bool{filepath.Join(directory, "taito-config.sh"): true},
		nil,
	); logic.found() {
		t.Errorf("found logic without environment tests: %+v", logic)
	}
}

func TestDifferentSettings(t *testing.T) {
	sample := map[string]string{
		"taito_env":        "dev",
		"taito_target_env": "pr-1",
		"taito_domain":     "pr-1.example.com",
		"db_database_name": "orders_pr_1",
		"taito_zone":       "acme",
		"lowercase":        "x",
		"SECONDS":          "2",
	}
	base := map[string]string{
		"taito_env":                "dev",
		"taito_target_env":         "dev",
		"taito_domain":             "dev.example.com",
		"db_database_name":         "orders_dev",
		"taito_zone":               "acme",
		"taito_basic_auth_enabled": "true",
		"SECONDS":                  "1",
	}

	got := differentSettings(sample, base)

	if !slices.Equal(
		got,
		[]string{"db_database_name", "taito_basic_auth_enabled", "taito_domain"},
	) {
		t.Errorf("differentSettings = %v", got)
	}
}

// patternRuns are evaluations of a project whose pr-* environments get
// their domain and database name from the name, in the way that value
// makes from the name.
func patternRuns(value func(name string) string) (map[string]LegacyRun, environmentLogic) {
	run := func(name, domain string) LegacyRun {
		return LegacyRun{
			Variables: map[string]string{
				"taito_project":      "orders",
				"taito_environments": "dev prod",
				"taito_domain":       domain,
				"db_database_name":   "orders_" + strings.ReplaceAll(name, "-", "_"),
			},
		}
	}

	runs := map[string]LegacyRun{
		"dev":   run("dev", "dev.example.com"),
		"prod":  run("prod", "orders.example.com"),
		"local": run("local", "localhost"),
	}
	sample := environmentSample{
		pattern: "pr-*",
		base:    "dev",
		name:    "pr-8642",
		check:   "pr-73",
		runs:    map[string]LegacyRun{},
	}

	for _, name := range sample.names() {
		sample.runs[name] = run(name, value(name))
		sample.runs[name].Variables["taito_env"] = "dev"
	}

	return runs, environmentLogic{
		tests:   map[string][]string{"scripts/main.sh": {"pr-*"}},
		samples: []environmentSample{sample},
	}
}

func TestMigratePatternEnvironments(t *testing.T) {
	runs, logic := patternRuns(func(name string) string { return name + ".dev.example.com" })
	migration, _, err := convertWithPatterns(
		migrator{directory: t.TempDir(), listed: []string{"dev", "prod"}, logic: logic},
		runs,
	)

	if err != nil || migration.Problem != nil ||
		!slices.Equal(migration.Patterns, []string{"pr-*"}) ||
		len(migration.Lost) > 0 {
		t.Fatalf(
			"migration %v, %v, patterns %v, lost %v\n%s",
			err,
			migration.Problem,
			migration.Patterns,
			migration.Lost,
			migration.YAML,
		)
	}

	for _, line := range []string{"      environment: dev\n", "        db_database_name: orders_pr_${env.suffix}\n",
		"        taito_domain: ${env.name}.dev.example.com\n", "\n\nenvironments:\n  dev: {}\n\n  local:\n",
		"\n\n  pr-*:\n    legacy:\n"} {
		if !strings.Contains(string(migration.YAML), line) {
			t.Errorf("taito.yaml lacks %q:\n%s", line, migration.YAML)
		}
	}

	// The length of the name cannot be written with the variables, so the
	// pattern is not written and the environments are lost.
	runs, logic = patternRuns(
		func(name string) string { return strconv.Itoa(len(name)) + ".dev.example.com" },
	)
	migration, _, err = convertWithPatterns(
		migrator{directory: t.TempDir(), listed: []string{"dev", "prod"}, logic: logic},
		runs,
	)

	if err != nil || migration.Problem != nil || len(migration.Patterns) > 0 ||
		!slices.Equal(migration.Lost, []string{"scripts/main.sh"}) ||
		strings.Contains(string(migration.YAML), "pr-") {
		t.Fatalf(
			"migration %v, %v, patterns %v, lost %v\n%s",
			err,
			migration.Problem,
			migration.Patterns,
			migration.Lost,
			migration.YAML,
		)
	}

	if !slices.ContainsFunc(migration.Notes, func(note MigrationNote) bool {
		return note.Subject == "environments.pr-*" && strings.Contains(
			note.Message,
			"not converted to a pattern: the settings of pr-8642 and pr-73 differ in more than the name, in legacy.variables.taito_domain",
		)
	}) {
		t.Errorf("notes %+v", migration.Notes)
	}
}

func TestReplaceSuffix(t *testing.T) {
	for text, want := range map[string]string{"pr_8642": "pr_${env.suffix}", "x86420": "x86420", "a8642b8642": "a${env.suffix}b${env.suffix}",
		"18642": "18642"} {
		if got := replaceSuffix(text, "8642"); got != want {
			t.Errorf("replaceSuffix(%q) = %q; want %q", text, got, want)
		}
	}
}

func TestTemplateOnly(t *testing.T) {
	logic := environmentLogic{
		tests: map[string][]string{
			"scripts/taito/config/main.sh": {"f-*", "h-*", "pr-*"},
			"scripts/taito/project.sh":     {"h-*"},
		},
	}
	known := map[string]bool{"/p/taito-config.sh": true, "/p/scripts/taito/env-dev.sh": true}
	sample := func(pattern, env string, sources ...string) environmentSample {
		run := LegacyRun{Variables: map[string]string{"taito_env": env}, Sources: sources}

		return environmentSample{
			pattern: pattern,
			runs:    map[string]LegacyRun{"a": run, "b": run},
		}
	}

	for _, test := range []struct {
		name   string
		sample environmentSample
		want   bool
	}{
		{
			"an environment of its own that only the template tests",
			sample("f-*", "f-8642", "/p/taito-config.sh", "/p/scripts/taito/env-dev.sh"),
			true,
		},
		{"runs as dev", sample("pr-*", "dev", "/p/taito-config.sh"), false},
		{
			"sources a file of its own",
			sample("f-*", "f-8642", "/p/taito-config.sh", "/p/scripts/taito/env-f.sh"),
			false,
		},
		{"tested by a project file", sample("h-*", "h-8642", "/p/taito-config.sh"), false},
	} {
		if got := logic.templateOnly(
			test.sample,
			[]string{"dev", "prod"},
			known,
		); got != test.want {
			t.Errorf("%s: templateOnly = %t", test.name, got)
		}
	}
}

// TestMigrateLeavesOutTemplatePatterns converts a project whose f-*
// environments only the template sets up: they are left out, without
// counting as lost, unless templatePatterns asks for them.
func TestMigrateLeavesOutTemplatePatterns(t *testing.T) {
	runs, logic := patternRuns(func(name string) string { return name + ".dev.example.com" })
	sample := &logic.samples[0]
	sample.pattern, sample.name, sample.check, sample.template = "f-*", "f-8642", "f-73", true
	sample.runs = map[string]LegacyRun{
		"f-8642": sample.runs["pr-8642"],
		"f-73":   sample.runs["pr-73"],
	}
	logic.tests = map[string][]string{"scripts/taito/config/main.sh": {"f-*"}}

	for name, run := range sample.runs {
		run.Variables["taito_env"] = name
		run.Variables["taito_domain"] = name + ".dev.example.com"
		run.Variables["db_database_name"] = "orders_" + strings.ReplaceAll(name, "-", "_")
	}

	migration, _, err := convertWithPatterns(
		migrator{directory: t.TempDir(), listed: []string{"dev", "prod"}, logic: logic},
		runs,
	)

	if err != nil || migration.Problem != nil || len(migration.Patterns) > 0 ||
		len(migration.Lost) > 0 || !slices.Equal(migration.LeftOut, []string{"f-*"}) ||
		strings.Contains(string(migration.YAML), "f-*") {
		t.Fatalf(
			"migration %v, %v, patterns %v, lost %v, left out %v\n%s",
			err,
			migration.Problem,
			migration.Patterns,
			migration.Lost,
			migration.LeftOut,
			migration.YAML,
		)
	}

	if !slices.ContainsFunc(migration.Notes, func(note MigrationNote) bool {
		return note.Kind == NoteReview && note.Subject == "environments" &&
			strings.HasPrefix(
				note.Message,
				"left out f-*: only the generic files of the Bash project template "+
					"(scripts/taito/config/main.sh)",
			) &&
			strings.HasSuffix(note.Message, "add them with --include-template-patterns")
	}) {
		t.Errorf("notes %+v", migration.Notes)
	}

	migration, _, err = convertWithPatterns(
		migrator{
			directory:        t.TempDir(),
			listed:           []string{"dev", "prod"},
			logic:            logic,
			templatePatterns: true,
		},
		runs,
	)

	if err != nil || migration.Problem != nil ||
		!slices.Equal(migration.Patterns, []string{"f-*"}) ||
		len(migration.LeftOut) > 0 ||
		len(migration.Lost) > 0 {
		t.Fatalf(
			"with template patterns: %v, %v, patterns %v, lost %v, left out %v\n%s",
			err,
			migration.Problem,
			migration.Patterns,
			migration.Lost,
			migration.LeftOut,
			migration.YAML,
		)
	}
}
