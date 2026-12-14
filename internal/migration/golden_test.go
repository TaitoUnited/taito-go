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

	migrated, err := project.MigrateLegacy(
		context.Background(),
		evaluator(t, root),
		project.MigrateOptions{
			ToolsVersion: "1.0.0",
			KnownCommand: func(words []string) bool {
				return slices.Contains(
					[]string{"database import", "secret export", "config validate"},
					strings.Join(words, " "),
				)
			},
		},
	)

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

		fmt.Fprintf(&text, "  + %s\n", strings.TrimSpace(edit.New))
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

			if migrated.Hybrid || strings.Contains(string(migrated.YAML), "\nlegacy:") {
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

			// The secrets of the Kubernetes project are on its checklist:
			// the migration cannot tell their store.
			if name == "fullstack" {
				if open := len(result.Open()); open != 6 {
					t.Errorf("the check found %d differences, not the 6 secrets", open)
				}

				result.Accept([]string{"*/secrets/*"})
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
