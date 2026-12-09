package cli

import (
	"bytes"
	"errors"
	"regexp"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/ui"
)

func writeTestReport(t *testing.T, out *bytes.Buffer, styled bool) {
	t.Helper()

	text := newReport(out)

	if styled {
		text = newReport(ui.Colours(out))
	}

	text.text("Taito CLI")
	text.line("Platform", "darwin/arm64")
	text.toned(ui.Good, "docker compose", "/usr/local/bin/docker")
	text.toned(ui.Bad, "psql", "not found on PATH")
	text.text("Plan")
	text.line("# Environment", "dev")
	text.line("# Tools image", "taito-tools:gcp")

	if err := text.flush(); err != nil {
		t.Fatal(err)
	}
}

func TestReportAlignsEachColumn(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	writeTestReport(t, &out, false)

	want := "Taito CLI\n" +
		"Platform        darwin/arm64\n" +
		"docker compose  /usr/local/bin/docker\n" +
		"psql            not found on PATH\n" +
		"Plan\n" +
		"# Environment  dev\n" +
		"# Tools image  taito-tools:gcp\n"

	if got := out.String(); got != want {
		t.Errorf("report:\n%s\nwant:\n%s", got, want)
	}
}

func TestReportStylesATerminal(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	writeTestReport(t, &out, true)

	want := "\x1b[1mTaito CLI\x1b[m\n" +
		"Platform        darwin/arm64\n" +
		"docker compose  \x1b[32m/usr/local/bin/docker\x1b[m\n" +
		"psql            \x1b[31mnot found on PATH\x1b[m\n" +
		"\x1b[1mPlan\x1b[m\n" +
		"\x1b[2m# Environment  dev\x1b[m\n" +
		"\x1b[2m# Tools image  taito-tools:gcp\x1b[m\n"

	if got := out.String(); got != want {
		t.Errorf("report:\n%q\nwant:\n%q", got, want)
	}
}

func TestWriteNote(t *testing.T) {
	t.Parallel()

	var plain, styled bytes.Buffer

	writeNote(&plain, ui.Bad, "unknown action %q", "nope")
	writeNote(ui.Colours(&styled), ui.Warn, "Docker is not installed")

	if got, want := plain.String(), "taito: unknown action \"nope\"\n"; got != want {
		t.Errorf("plain note = %q, want %q", got, want)
	}

	if got, want := styled.String(), "\x1b[1;33mtaito:\x1b[m Docker is not installed\n"; got != want {
		t.Errorf("styled note = %q, want %q", got, want)
	}
}

func TestDoctorToolTones(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		tool toolCheck
		want ui.Tone
	}{
		"found":            {tool: toolCheck{Path: "/usr/bin/git"}, want: ui.Good},
		"missing":          {tool: toolCheck{}, want: ui.Bad},
		"wrong version":    {tool: toolCheck{Path: "/usr/bin/helm", Problem: "too old"}, want: ui.Bad},
		"missing optional": {tool: toolCheck{Optional: true}, want: ui.Warn},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if got := test.tool.tone(); got != test.want {
				t.Errorf("tone = %v, want %v", got, test.want)
			}
		})
	}
}

func TestPlanStepDimsTheDirectory(t *testing.T) {
	t.Parallel()

	var plain, styled bytes.Buffer

	step := process.New("/home/me/acme", "docker", "compose", "up")

	if err := errors.Join(writePlanStep(&plain, step), writePlanStep(ui.Colours(&styled), step)); err != nil {
		t.Fatal(err)
	}

	if got, want := plain.String(), "cd /home/me/acme && docker compose up\n"; got != want {
		t.Errorf("plain step = %q, want %q", got, want)
	}

	if got, want := styled.String(), "\x1b[2mcd /home/me/acme && \x1b[mdocker compose up\n"; got != want {
		t.Errorf("styled step = %q, want %q", got, want)
	}
}

func TestDoctorShowsToolsAsATableInATerminal(t *testing.T) {
	t.Parallel()

	report := doctorReport{
		Platform: "darwin/arm64", Directory: "/home/me/shop", Runtime: "/opt/taito/legacy/src/taito", ToolsMode: "host",
		Tools: []toolCheck{
			{Name: "git", Path: "/usr/bin/git"},
			{Name: "helm", Path: "/usr/bin/helm", Version: "v3.1.0", Problem: "the project requires version 4"},
			{Name: "psql", Install: "brew install libpq", Required: "18"},
			{Name: "bats", Optional: true},
		},
		Extensions: []extensionCheck{},
	}

	var plain, terminal bytes.Buffer

	if err := errors.Join(report.writeText(&plain), report.writeText(ui.Colours(&terminal))); err != nil {
		t.Fatal(err)
	}

	wantPlain := "Taito CLI\n" +
		"Platform               darwin/arm64\n" +
		"Directory              /home/me/shop\n" +
		"Config                 no taito-config.sh found\n" +
		"Compatibility runtime  /opt/taito/legacy/src/taito\n" +
		"Tools                  host\n" +
		"git                    /usr/bin/git\n" +
		"helm                   /usr/bin/helm (v3.1.0): the project requires version 4\n" +
		"psql                   not found on PATH; install: brew install libpq (the project requires 18)\n" +
		"bats                   not found on PATH (optional)\n"

	if got := plain.String(); got != wantPlain {
		t.Errorf("plain report:\n%s\nwant:\n%s", got, wantPlain)
	}

	wantTable := "" +
		"╭──────┬───────────────────┬─────────┬──────────────────────────────────────────────────────╮\n" +
		"│ Tool │ Location          │ Version │ Notes                                                │\n" +
		"├──────┼───────────────────┼─────────┼──────────────────────────────────────────────────────┤\n" +
		"│ git  │ /usr/bin/git      │         │                                                      │\n" +
		"│ helm │ /usr/bin/helm     │ v3.1.0  │ the project requires version 4                       │\n" +
		"│ psql │ not found on PATH │         │ install: brew install libpq; the project requires 18 │\n" +
		"│ bats │ not found on PATH │         │ optional                                             │\n" +
		"╰──────┴───────────────────┴─────────┴──────────────────────────────────────────────────────╯\n"

	wantProject := "Taito CLI\n" +
		"╭───────────────────────┬─────────────────────────────╮\n" +
		"│ Platform              │ darwin/arm64                │\n" +
		"│ Directory             │ /home/me/shop               │\n" +
		"│ Config                │ no taito-config.sh found    │\n" +
		"│ Compatibility runtime │ /opt/taito/legacy/src/taito │\n" +
		"│ Tools                 │ host                        │\n" +
		"╰───────────────────────┴─────────────────────────────╯\n"

	if got, want := stripStyles(terminal.String()), wantProject+"\n"+wantTable; got != want {
		t.Errorf("terminal report:\n%s\nwant:\n%s", got, want)
	}

	if !strings.Contains(terminal.String(), "\x1b[31mnot found on PATH\x1b[m") {
		t.Errorf("a missing tool is not red:\n%q", terminal.String())
	}
}

var stylePattern = regexp.MustCompile(`\x1b\[[0-9;]*m`)

func stripStyles(text string) string { return stylePattern.ReplaceAllString(text, "") }
