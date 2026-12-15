package migration

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/project"
)

// The evaluation writes every variable of the configuration to a
// temporary file, which is removed also when the configuration sets an
// EXIT trap of its own, and an error does not show a password that has a
// dollar sign.
func TestEvaluateLeavesNoVariablesBehind(t *testing.T) {
	temporary := t.TempDir()
	t.Setenv("TMPDIR", temporary)

	root := t.TempDir()
	config := filepath.Join(root, project.LegacyConfigName)

	write := func(content string) {
		t.Helper()

		if err := os.WriteFile(config, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	left := func() []string {
		t.Helper()

		entries, err := os.ReadDir(temporary)

		if err != nil {
			t.Fatal(err)
		}

		var names []string

		for _, entry := range entries {
			names = append(names, entry.Name())
		}

		return names
	}

	write("trap ':' EXIT\ntaito_project=shop\ndb_database_password='not-to-keep'\n")

	run, err := evaluator(t, root).Evaluate(context.Background(), "dev")

	if err != nil || run.Variables["taito_project"] != "shop" {
		t.Fatalf("evaluate: %v, %v", err, run.Variables)
	}

	if names := left(); len(names) != 0 {
		t.Errorf("files left in the temporary directory: %v", names)
	}

	write("echo 'DB_PASSWORD=\"dummy$example!\"' >&2\nexit 7\n")

	_, err = evaluator(t, root).Evaluate(context.Background(), "dev")

	if err == nil || strings.Contains(err.Error(), "dummy") ||
		!strings.Contains(err.Error(), "DB_PASSWORD=[secret]") {
		t.Errorf("error: %v", err)
	}

	if names := left(); len(names) != 0 {
		t.Errorf("files left after an error: %v", names)
	}
}
