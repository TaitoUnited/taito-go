package migration

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/shellargs"
)

var update = flag.Bool("update", false, "rewrite the golden files of the migrations")

// fixture copies a project of testdata to a temporary directory, where
// its gitignore file gets its name, and returns the directory.
func fixture(t *testing.T, name string) string {
	t.Helper()

	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash is not installed")
	}

	root, err := filepath.EvalSymlinks(t.TempDir())

	if err != nil {
		t.Fatal(err)
	}

	if err := os.CopyFS(root, os.DirFS(filepath.Join("testdata", name))); err != nil {
		t.Fatal(err)
	}

	if err := os.RemoveAll(filepath.Join(root, "golden")); err != nil {
		t.Fatal(err)
	}

	if err := os.Rename(
		filepath.Join(root, "gitignore"),
		filepath.Join(root, ".gitignore"),
	); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}

	if _, err := os.Stat(filepath.Join(root, "github")); err == nil {
		if err := os.Rename(
			filepath.Join(root, "github"),
			filepath.Join(root, ".github"),
		); err != nil {
			t.Fatal(err)
		}
	}

	return root
}

func evaluator(t *testing.T, root string) project.LegacyEvaluator {
	t.Helper()

	return project.LegacyEvaluator{
		File:    filepath.Join(root, project.LegacyConfigName),
		Home:    t.TempDir(),
		Path:    os.Getenv("PATH"),
		Timeout: time.Minute,
		Runner:  process.Exec{},
	}
}

func migrate(t *testing.T, root string) project.Migration {
	t.Helper()

	return migrateWith(t, root, project.MigrateOptions{})
}

// migrateWith migrates the project at root with the selection of options.
func migrateWith(t *testing.T, root string, options project.MigrateOptions) project.Migration {
	t.Helper()

	options.ToolsVersion = "1.0.0"
	options.KnownCommand = func(words []string) bool {
		return slices.Contains(
			[]string{"database import", "secret export", "config validate"},
			strings.Join(words, " "),
		)
	}

	migrated, err := project.MigrateLegacy(context.Background(), evaluator(t, root), options)

	if err != nil || migrated.Problem != nil {
		t.Fatalf("migrate: %v, %v\n%s", err, migrated.Problem, migrated.YAML)
	}

	return migrated
}

// describeEdits writes the edits as a report lists them.
func describeEdits(edits []project.FileEdit) string {
	var text strings.Builder

	for _, edit := range edits {
		fmt.Fprintf(&text, "%s:%d\n", edit.File, edit.Line)

		if edit.Old != "" {
			fmt.Fprintf(&text, "  - %s\n", strings.TrimSpace(edit.Old))
		}

		if edit.Delete {
			continue
		}

		for _, line := range strings.Split(edit.New, "\n") {
			fmt.Fprintf(&text, "  + %s\n", strings.TrimSpace(line))
		}
	}

	return text.String()
}

// golden compares text with a golden file of the fixture, or rewrites the
// file with -update.
func golden(t *testing.T, name, file, text string) {
	t.Helper()

	path := filepath.Join("testdata", name, "golden", file)

	if *update {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, []byte(text), 0o644); err != nil { //nolint:gosec // a fixture
			t.Fatal(err)
		}

		return
	}

	expected, err := os.ReadFile(path)

	if err != nil {
		t.Fatal(err)
	}

	if string(expected) != text {
		t.Errorf(
			"%s differs from %s; run go test ./internal/migration -update and review the diff\n%s",
			file,
			path,
			text,
		)
	}
}

// check compares the migrated project in root with its taito-config.sh
// for every environment and a sample of every pattern.
func check(t *testing.T, root string) Result {
	t.Helper()

	file, err := project.LoadFile(filepath.Join(root, project.ConfigName))

	if err != nil {
		t.Fatal(err)
	}

	if err := file.Validate(); err != nil {
		t.Fatal(err)
	}

	result := Result{}

	for _, sample := range file.Samples("") {
		config, err := file.Resolve(sample.Name)

		if err != nil {
			t.Fatal(err)
		}

		run, err := evaluator(t, root).Evaluate(context.Background(), sample.Name)

		if err != nil {
			t.Fatal(err)
		}

		Environment(&result, config, run.Variables)
	}

	result.Sort()

	return result
}

// TestGoldenMigrations migrates the projects of testdata, which are
// modelled on projects of Taito CLI (Bash), and compares the taito.yaml,
// the edits of the project files and the checklist with the golden files.
// It then makes the edits and checks that the migrated project gives its
// files what taito-config.sh gave them, and that a second migration has
// nothing left to edit.
func TestGoldenMigrations(t *testing.T) {
	for _, name := range []string{"fullstack", "pr-environments"} {
		t.Run(name, func(t *testing.T) {
			root := fixture(t, name)
			migrated := migrate(t, root)

			if strings.Contains(string(migrated.YAML), "\nlegacy:") {
				t.Fatalf("the migration has a legacy section:\n%s", migrated.YAML)
			}

			golden(t, name, "taito.yaml", string(migrated.YAML))
			golden(t, name, "edits.txt", describeEdits(migrated.Edits))
			golden(t, name, "checklist.md", string(project.ChecklistMarkdown(migrated.Checklist)))
			golden(t, name, "dropped.txt", strings.Join(migrated.Dropped, "\n")+"\n")

			if err := os.WriteFile(
				filepath.Join(root, project.ConfigName), migrated.YAML, 0o600,
			); err != nil {
				t.Fatal(err)
			}

			if err := project.ApplyEdits(root, migrated.Edits); err != nil {
				t.Fatal(err)
			}

			result := check(t, root)

			// The settings that scripts/helm.yaml of the Kubernetes project
			// reads and nothing sets are on its checklist, and make the
			// values of dev, prod and the pull requests differ. The
			// migration writes the Kubernetes secrets of the kubectl plugin,
			// so they do not.
			if name == "fullstack" {
				if open := len(result.Open()); open != 3 {
					t.Errorf(
						"the check found %d differences, not the values of 3 environments: %+v",
						open,
						result.Open(),
					)
				}

				result.Accept([]string{"*/helm:app/values"})
			}

			if open := result.Open(); len(open) > 0 || result.Compared == 0 {
				t.Errorf("the check found differences in %d values: %+v", result.Compared, open)
			}

			again := migrate(t, root)

			if len(again.Edits) > 0 {
				t.Errorf("the second migration still edits:\n%s", describeEdits(again.Edits))
			}

			if string(again.YAML) != string(migrated.YAML) {
				t.Errorf("the second migration writes another taito.yaml:\n%s", again.YAML)
			}
		})
	}
}

// Every task that the migration writes has a place for the arguments that
// the Bash version passed to its script, and install, which took none,
// refuses them.
func TestMigratedTasksTakeArguments(t *testing.T) {
	refused := map[string]string{"install": "ends in 'fi'"}

	for _, name := range []string{"fullstack", "pr-environments"} {
		root := fixture(t, name)
		migrated := migrate(t, root)

		if err := os.WriteFile(
			filepath.Join(root, project.ConfigName), migrated.YAML, 0o600,
		); err != nil {
			t.Fatal(err)
		}

		file, err := project.LoadFile(filepath.Join(root, project.ConfigName))

		if err != nil {
			t.Fatal(err)
		}

		for _, sample := range file.Samples("") {
			config, err := file.Resolve(sample.Name)

			if err != nil {
				t.Fatal(err)
			}

			for task, settings := range config.Tasks {
				place := shellargs.Read(settings.Command.Shell)
				takes := place.References || place.Appended != ""

				if takes != (refused[task] == "") || place.Reason != refused[task] {
					t.Errorf("%s, %s, task %s: %+v", name, sample.Name, task, place)
				}
			}
		}
	}
}

// A task and the task of its environment share an address, which the
// migration tells.
func TestMigrationNotesAmbiguousTasks(t *testing.T) {
	var notes []string

	for _, note := range migrate(t, fixture(t, "fullstack")).Notes {
		if note.Kind == project.NoteReview && note.Subject == "tasks" {
			notes = append(notes, note.Message)
		}
	}

	if len(notes) != 1 || !strings.Contains(notes[0], "'taito-go release:prod' is refused") {
		t.Errorf("notes: %q", notes)
	}
}

// The item that asks for a run of the CI/CD workflow stays when the
// workflow no longer names an image: with the action of the Go version it
// lists the lines that run Taito, until a person marks it as done.
func TestCIItemStaysWithTheAction(t *testing.T) {
	root := fixture(t, "pr-environments")
	workflow := `name: Pipeline
on: [push]
jobs:
  deploy:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: TaitoUnited/taito-go@v1.0.0
      - run: taito-go deploy --env dev --image-tag "${IMAGE_TAG}-untested"
`

	path := filepath.Join(root, ".github", "workflows", "pipeline.yaml")

	if err := os.WriteFile(path, []byte(workflow), 0o644); err != nil { //nolint:gosec // a fixture
		t.Fatal(err)
	}

	var item *project.ChecklistItem

	for _, candidate := range migrate(t, root).Checklist {
		if candidate.ID == "ci-workflow" {
			item = &candidate
		}
	}

	if item == nil {
		t.Fatal("the checklist has no ci-workflow item")
	}

	var lines []int

	for _, use := range item.Uses {
		lines = append(lines, use.Line)
	}

	if !slices.Equal(lines, []int{8, 9}) {
		t.Errorf("lines %v, want the action and the command", lines)
	}
}

// A cloudRun section that a person adds after the migration, as the
// checklist asks, sets settings that taito-config.sh never had. The check
// counts them as additions, not as differences to accept.
func TestCheckCountsNewSectionsAsAdditions(t *testing.T) {
	root := fixture(t, "pr-environments")
	migrated := migrate(t, root)
	section := `
cloudRun:
  project: ${var.resource_namespace_id}
  region: europe-north1
  targets:
    server: billing-${env.name}-server
`
	yaml := strings.Replace(
		string(migrated.YAML),
		"\nenvironments:\n",
		section+"\nenvironments:\n",
		1,
	)
	yaml = strings.Replace(yaml, "\n  local:\n", "\n  local:\n    cloudRun: null\n", 1)

	if !strings.Contains(yaml, "cloudRun: null") || !strings.Contains(yaml, "\ncloudRun:\n") {
		t.Fatalf("the fixture has no environments.local:\n%s", migrated.YAML)
	}

	if err := os.WriteFile(
		filepath.Join(root, project.ConfigName),
		[]byte(yaml),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	if err := project.ApplyEdits(root, migrated.Edits); err != nil {
		t.Fatal(err)
	}

	result := check(t, root)

	if open := result.Open(); len(open) > 0 {
		t.Errorf("the check found differences: %+v", open)
	}

	var names []string

	for _, addition := range result.Additions {
		names = append(names, addition.Key())
	}

	if !slices.Contains(names, "dev/sections/gcp_run_service_server") ||
		slices.ContainsFunc(
			names,
			func(name string) bool { return strings.HasPrefix(name, "local/") },
		) {
		t.Errorf("additions %v, want the service of the remote environments", names)
	}
}

// TestUnlistedEnvironment leaves out an environment that the configuration
// tests by name and taito_environments does not list, such as canary, with
// an item to decide, and writes it when --env names it or the patterns of
// the template are included.
func TestUnlistedEnvironment(t *testing.T) {
	root := fixture(t, "fullstack")
	extends := "  canary:\n    extends: prod\n"

	migrated := migrateWith(t, root, project.MigrateOptions{})

	if strings.Contains(string(migrated.YAML), "canary") ||
		!slices.Contains(migrated.LeftOut, "canary") || len(migrated.Lost) > 0 {
		t.Errorf("left out %v, lost %v\n%s", migrated.LeftOut, migrated.Lost, migrated.YAML)
	}

	if !slices.ContainsFunc(migrated.Checklist, func(item project.ChecklistItem) bool {
		return item.ID == "unlisted-environment:canary" && item.Kind == project.ItemDecide &&
			strings.Contains(item.Do, "--env dev,prod,canary")
	}) {
		t.Errorf("checklist %+v", migrated.Checklist)
	}

	for name, options := range map[string]project.MigrateOptions{
		"named":    {Environments: []string{"dev", "prod", "canary"}},
		"template": {TemplatePatterns: true},
	} {
		migrated := migrateWith(t, root, options)
		document := string(migrated.YAML)

		if !strings.Contains(document, extends) || !strings.Contains(document, "  pr-*:\n") ||
			slices.Contains(migrated.LeftOut, "canary") {
			t.Errorf("%s: left out %v\n%s", name, migrated.LeftOut, document)
		}
	}

	// A later run over a taito.yaml that defines canary, as one written
	// with --env does, does not report it as left out again.
	later := migrateWith(t, root, project.MigrateOptions{DefinedNames: []string{"canary"}})

	if slices.Contains(later.LeftOut, "canary") ||
		slices.ContainsFunc(later.Checklist, func(item project.ChecklistItem) bool {
			return item.ID == "unlisted-environment:canary"
		}) {
		t.Errorf("a defined canary is left out: %v", later.LeftOut)
	}
}
