package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process/processtest"
	"github.com/TaitoUnited/taito-go/internal/ui"
)

// invokeInTerminal runs taito with args in a project created from config,
// with stdout as a terminal.
func invokeInTerminal(t *testing.T, config string, args ...string) result {
	t.Helper()

	directory := t.TempDir()

	if err := os.WriteFile(
		filepath.Join(directory, "taito.yaml"),
		[]byte(config),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer

	runner := &processtest.Runner{}
	app := &App{
		Stdin:  strings.NewReader(""),
		Stdout: ui.Colours(&stdout),
		Stderr: &stderr,
		Runner: runner,
		Dir:    directory,
	}
	err := run(context.Background(), app, args)

	return result{stdout.String(), stderr.String(), err, runner}
}

func TestUnknownActionComesBeforeTheOptions(t *testing.T) {
	for _, args := range [][]string{
		{"database", "conect", "--env", "dev", "--plan", "database"},
		{"database", "conect", "--output", "json", "database"},
		{"--plan", "database", "conect", "database"},
	} {
		out := invoke(t, fixtureConfig, args...)
		code, message := exitStatus(out.err)

		for _, want := range []string{`unknown database action "conect"; did you mean "connect"?`, "Actions: ", "connect, "} {
			if code != 2 || !strings.Contains(message, want) {
				t.Errorf("%q: exit %d, %q lacks %q", args, code, message, want)
			}
		}

		if strings.Contains(message, "does not support") {
			t.Errorf("%q: %q", args, message)
		}
	}

	// Every group reports its actions.
	out := invoke(t, fixtureConfig, "--plan", "kubernetes", "staus")

	if _, message := exitStatus(out.err); !strings.Contains(message, `did you mean "status"?`) {
		t.Errorf("kubernetes staus: %q", message)
	}
}

func TestCommandQuotedAsOneWord(t *testing.T) {
	out := invoke(t, fixtureConfig, "--plan", "database connect database", "--env", "dev")
	code, message := exitStatus(out.err)

	if code != 2 || !strings.Contains(message, "pass its words separately") ||
		!strings.Contains(message, "taito-go --plan database connect database --env dev") {
		t.Fatalf("exit %d, %q", code, message)
	}
}

func TestLinksJSON(t *testing.T) {
	config := "version: 1\nlinks:\n  docs:\n    url: https://example.com/docs\nenvironments:\n  dev: {}\n"
	out := invoke(t, config, "links", "--env", "dev", "--output", "json")

	if out.err != nil {
		t.Fatal(out.err)
	}

	var list struct {
		SchemaVersion int                        `json:"schemaVersion"`
		ConfigPath    string                     `json:"configPath"`
		Environment   string                     `json:"environment"`
		Links         map[string]json.RawMessage `json:"links"`
	}

	if err := json.Unmarshal([]byte(out.stdout), &list); err != nil {
		t.Fatal(err)
	}

	if list.SchemaVersion != 1 || !strings.HasSuffix(list.ConfigPath, "taito.yaml") ||
		list.Environment != "dev" ||
		list.Links["docs"] == nil {
		t.Fatalf("links: %s", out.stdout)
	}

	out = invoke(t, "version: 1\n", "links", "--output", "json")

	if out.err != nil || !strings.Contains(out.stdout, `"links":{}`) {
		t.Fatalf("no links: %v, %s", out.err, out.stdout)
	}
}

func TestLinksNoteWhereTheLinksAre(t *testing.T) {
	legacy := "version: 1\nlegacy:\n  variables:\n    link_urls: '* docs=https://example.com/docs Docs'\n"
	out := invoke(t, legacy, "links")

	if out.err != nil || out.stdout != "" ||
		!strings.Contains(out.stderr, "legacy.variables.link_urls") ||
		!strings.Contains(out.stderr, "taito-go open NAME:ENV") {
		t.Fatalf("legacy links: %v, %q, %q", out.err, out.stdout, out.stderr)
	}

	// Without links, a pipe gets nothing and a terminal a note.
	out = invoke(t, "version: 1\n", "links")

	if out.err != nil || out.stdout != "" || out.stderr != "" {
		t.Fatalf("piped: %v, %q, %q", out.err, out.stdout, out.stderr)
	}

	out = invokeInTerminal(t, "version: 1\n", "links")

	if out.err != nil || !strings.Contains(out.stderr, "no links in taito.yaml") {
		t.Fatalf("terminal: %v, %q", out.err, out.stderr)
	}

	out = invokeInTerminal(t, "version: 1\n", "task", "list")

	if out.err != nil || !strings.Contains(out.stderr, "no tasks in taito.yaml") {
		t.Fatalf("tasks in a terminal: %v, %q", out.err, out.stderr)
	}

	out = invoke(t, "version: 1\n", "task", "list")

	if out.err != nil || out.stdout != "" || out.stderr != "" {
		t.Fatalf("tasks piped: %v, %q, %q", out.err, out.stdout, out.stderr)
	}
}

func TestRandomJSONHasASchemaVersion(t *testing.T) {
	out := invoke(t, "", "random", "uuid", "--output", "json")

	var value struct {
		SchemaVersion int    `json:"schemaVersion"`
		Value         string `json:"value"`
	}

	if err := json.Unmarshal(
		[]byte(out.stdout),
		&value,
	); out.err != nil || err != nil || value.SchemaVersion != 1 ||
		value.Value == "" {
		t.Fatalf("random: %v, %v, %s", out.err, err, out.stdout)
	}
}

func TestHelpListsOnlySupportedGlobalOptions(t *testing.T) {
	for _, test := range []struct {
		args []string
		want []string
		not  []string
	}{
		{args: []string{"doctor", "--help"}, want: []string{"--env", "--verbose", "--output"}, not: []string{"--plan"}},
		{args: []string{"readme", "--help"}, want: []string{"--env"}, not: []string{"--plan", "--output"}},
		{args: []string{"task", "list", "--help"}, want: []string{"--output"}, not: []string{"--plan"}},
		{args: []string{"task", "run", "--help"}, want: []string{"--plan", "--output"}},
		{
			args: []string{"environment", "destroy", "--help"},
			want: []string{"always asks", "--dry-run cannot preview"},
			not:  []string{"A workflow with a destroy"},
		},
		{args: []string{"environment", "info", "--help"}, want: []string{"--yes", "--plan"}, not: []string{"--image-tag", "--dry-run"}},
		{args: []string{"environment", "output", "--help"}, not: []string{"--image-tag", "--dry-run"}},
		{args: []string{"environment", "apply", "--help"}, want: []string{"--image-tag", "--dry-run", "A workflow with a destroy"}},
	} {
		out := invoke(t, "", test.args...)

		if out.err != nil {
			t.Errorf("%q: %v", test.args, out.err)
			continue
		}

		for _, want := range test.want {
			if !strings.Contains(out.stdout, want) {
				t.Errorf("%q lacks %q:\n%s", test.args, want, out.stdout)
			}
		}

		for _, not := range test.not {
			if strings.Contains(out.stdout, not) {
				t.Errorf("%q has %q:\n%s", test.args, not, out.stdout)
			}
		}
	}

	// Hiding is per help: the root help still lists every option.
	out := invoke(t, "", "--help")

	if !strings.Contains(out.stdout, "--plan") || !strings.Contains(out.stdout, "--output") {
		t.Fatalf("root help:\n%s", out.stdout)
	}
}
