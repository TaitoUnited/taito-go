package cli

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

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

// TestExamplesUseExistingCommands checks that every taito-go command in
// the examples of the commands is a native command.
func TestExamplesUseExistingCommands(t *testing.T) {
	root := newRoot(&App{})

	for _, cmd := range entries(root) {
		if cmd.Example == "" {
			t.Errorf("%s has no examples", synopsis(cmd))
			continue
		}

		for line := range strings.Lines(cmd.Example) {
			line = strings.TrimSpace(line)
			_, invocation, found := strings.Cut(" "+line, " "+rootName+" ")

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

// TestCommandNameComesFromTheConstant fails when help, usage lines,
// examples or the generated reference name a command of the Go command
// tree as taito COMMAND, instead of rootName COMMAND: the Go version is
// taito-go, and Taito CLI (Bash), which may be installed next to it, is
// taito. Text about the commands of Taito CLI (Bash), such as
// 'taito env apply', names no command of the Go command tree.
func TestCommandNameComesFromTheConstant(t *testing.T) {
	root := newRoot(&App{})
	stale := staleCommandName(root)

	for _, cmd := range append(entries(root), root) {
		args := append(strings.Fields(strings.TrimPrefix(cmd.CommandPath(), rootName)), "--help")
		out := invoke(t, "", args...)
		texts := map[string]string{
			"help":    out.stdout,
			"use":     cmd.Use,
			"short":   cmd.Short,
			"long":    cmd.Long,
			"example": cmd.Example,
		}

		cmd.Flags().VisitAll(func(flag *pflag.Flag) { texts["option --"+flag.Name] = flag.Usage })

		for what, text := range texts {
			if match := stale.FindString(text); match != "" {
				t.Errorf("%s: %s says %q; use rootName", strings.Join(args, " "), what, match)
			}
		}
	}

	pages, err := docgen.Reference(root)

	if err != nil {
		t.Fatal(err)
	}

	for name, page := range pages {
		if match := stale.FindString(string(page)); match != "" && strings.HasPrefix(name, "cli/") {
			t.Errorf("reference page %s says %q; use rootName", name, match)
		}
	}
}

// staleCommandName matches taito followed by a command of the Go command
// tree or by an option, as a command line names it.
func staleCommandName(root *cobra.Command) *regexp.Regexp {
	var names []string

	for _, cmd := range root.Commands() {
		names = append(names, regexp.QuoteMeta(cmd.Name()))
	}

	return regexp.MustCompile(`(^|[^\w./~-])taito ((` + strings.Join(names, "|") + `)\b|--?[a-z])`)
}

func TestStaleCommandNameFindsTheOldName(t *testing.T) {
	stale := staleCommandName(newRoot(&App{}))

	for text, want := range map[string]bool{
		"Run 'taito config validate'": true, "  taito database connect app": true, "taito --help": true,
		rootName + " config validate": false, "Taito CLI (Bash) 'taito env apply'": false, "~/.taito config": false,
		"taito.yaml": false, "taito-config.sh": false,
	} {
		if got := stale.MatchString(text); got != want {
			t.Errorf("%q: matched %v, want %v", text, got, want)
		}
	}
}
