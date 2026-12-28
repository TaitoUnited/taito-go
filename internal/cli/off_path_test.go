package cli

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/ui"
)

// kegs makes a Homebrew prefix with the tools of formula, which Homebrew
// does not link into its bin directory.
func kegs(t *testing.T, formula string, tools ...string) string {
	t.Helper()

	prefix := t.TempDir()
	directory := filepath.Join(prefix, "opt", formula, "bin")

	if err := os.MkdirAll(directory, 0o750); err != nil {
		t.Fatal(err)
	}

	for _, tool := range tools {
		//nolint:gosec // a program has to be executable
		if err := os.WriteFile(
			filepath.Join(directory, tool),
			[]byte("#!/bin/sh\n"),
			0o700,
		); err != nil {
			t.Fatal(err)
		}
	}

	return prefix
}

func TestOffPathFindsKegOnlyTools(t *testing.T) {
	t.Parallel()

	empty := t.TempDir()
	postgres := kegs(t, "libpq", "psql", "pg_dump")
	mysql := kegs(t, "mysql-client", "mysql")
	prefixes := []string{empty, postgres, mysql}

	for _, test := range []struct {
		name, tool, platform, want string
	}{
		{"psql", "psql", "darwin", filepath.Join(postgres, "opt/libpq/bin")},
		{"mysql", "mysql", "darwin", filepath.Join(mysql, "opt/mysql-client/bin")},
		{"not in the formula", "pg_restore", "darwin", ""},
		{"not installed", "mysqldump", "darwin", ""},
		{"a formula that Homebrew links", "kubectl", "darwin", ""},
		{"Linux", "psql", "linux", ""},
	} {
		if got := offPath(test.tool, test.platform, prefixes); got != test.want {
			t.Errorf("%s: offPath = %q, want %q", test.name, got, test.want)
		}
	}

	// Every keg-only tool has the hint to install its formula.
	for tool, formula := range kegOnly {
		if got := installHint(tool, "darwin"); got != "brew install "+formula {
			t.Errorf("%s: the hint is %q and the formula %s", tool, got, formula)
		}
	}
}

func TestMissingToolHint(t *testing.T) {
	t.Parallel()

	prefix := kegs(t, "libpq", "psql")
	directory := filepath.Join(prefix, "opt/libpq/bin")
	missing := func(name string) error {
		return &process.Error{
			Command: process.New("", name),
			Err:     &exec.Error{Name: name, Err: exec.ErrNotFound},
		}
	}
	want := "psql is in " + directory + ", which is not on PATH. Add it, such as in ~/.zshrc:\n" +
		`  export PATH="` + directory + `:$PATH"`

	for _, test := range []struct {
		name string
		err  error
		want string
	}{
		{"direct", missing("psql"), want},
		{"wrapped", fmt.Errorf("connect: %w", missing("psql")), want},
		{"a step", &process.StepError{Index: 1, Total: 2, Err: missing("psql")}, want},
		{"not installed", missing("pg_dump"), ""},
		{"another error", &exec.Error{Name: "psql", Err: os.ErrPermission}, ""},
		{"none", nil, ""},
	} {
		if got := missingToolHint(test.err, "darwin", []string{prefix}); got != test.want {
			t.Errorf("%s: hint = %q, want %q", test.name, got, test.want)
		}
	}
}

func TestDoctorShowsHowToAddAToolToPath(t *testing.T) {
	t.Parallel()

	const directory = "/opt/homebrew/opt/libpq/bin"

	report := doctorReport{Platform: "darwin/arm64", ToolsMode: "host"}

	for _, name := range []string{"pg_dump", "psql"} {
		report.Tools = append(report.Tools, toolCheck{
			Name: name, OffPath: directory, AddToPath: addToPath(directory),
		})
	}

	if report.problems() != 2 {
		t.Errorf("problems = %d: a tool outside PATH is missing", report.problems())
	}

	var plain, terminal bytes.Buffer

	if err := report.writeText(&plain); err != nil {
		t.Fatal(err)
	}

	if err := report.writeText(ui.Colours(&terminal)); err != nil {
		t.Fatal(err)
	}

	line := `export PATH="/opt/homebrew/opt/libpq/bin:$PATH"`

	if want := "psql       not found on PATH; installed in " + directory + ", add it: " +
		line + "\n"; !strings.Contains(plain.String(), want) {
		t.Errorf("plain report:\n%s\nwant the line %s", plain.String(), want)
	}

	// The line to copy comes once, on a line of its own.
	text := stripStyles(terminal.String())

	if !strings.Contains(text, "installed in "+directory) ||
		!strings.Contains(text, "\n  "+line+"\n") || strings.Count(text, line) != 1 {
		t.Errorf("terminal report:\n%s", text)
	}
}
