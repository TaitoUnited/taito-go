package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/docgen"
)

const regenerate = "run `make docs` (go run ./cmd/taito docs reference --out docs/src/content/docs/reference, " +
	"and docs schema for docs/public/schema) and commit the result"

// TestReferenceIsCurrent fails when the committed reference pages or
// schemas differ from what the commands and configuration types generate.
func TestReferenceIsCurrent(t *testing.T) {
	pages, err := docgen.Reference(newRoot(&App{}))

	if err != nil {
		t.Fatal(err)
	}

	for _, problem := range docgen.Diff(pages, filepath.Join("..", "..", "docs", "src", "content", "docs", "reference")) {
		t.Errorf("reference page %s: %s", problem, regenerate)
	}

	for file, plugin := range map[string]bool{"taito.schema.json": false, "taito-plugin.schema.json": true} {
		want, err := docgen.Schema(plugin)

		if err != nil {
			t.Fatal(err)
		}

		got, err := os.ReadFile(filepath.Join("..", "..", "docs", "public", "schema", file))

		if err != nil || string(got) != string(want) {
			t.Errorf("docs/public/schema/%s is stale: %s", file, regenerate)
		}
	}
}

// TestExamplesUseExistingCommands checks that every taito command in the
// examples of the commands is a native command.
func TestExamplesUseExistingCommands(t *testing.T) {
	root := newRoot(&App{})

	for _, cmd := range entries(root) {
		if cmd.Example == "" {
			t.Errorf("%s has no examples", synopsis(cmd))
			continue
		}

		for line := range strings.Lines(cmd.Example) {
			line = strings.TrimSpace(line)
			_, invocation, found := strings.Cut(" "+line, " taito ")

			if strings.HasPrefix(line, "#") || !found {
				continue
			}

			found = false

			if match, _, err := root.Find(strings.Fields(invocation)); err == nil && match != root {
				found = isNative(root, strings.Fields(invocation))
			}

			if !found {
				t.Errorf("%s: example %q is not a native command", synopsis(cmd), line)
			}
		}
	}
}
