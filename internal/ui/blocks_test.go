package ui

import (
	"bytes"
	"github.com/charmbracelet/x/ansi"
	"strings"
	"testing"
)

// plain and styled return what blocks print outside a terminal and in one.
func plain(t *testing.T, blocks ...Block) string {
	t.Helper()

	var out bytes.Buffer

	if err := Write(&out, blocks...); err != nil {
		t.Fatal(err)
	}

	return out.String()
}

func styled(t *testing.T, blocks ...Block) string {
	t.Helper()

	var out bytes.Buffer

	if err := Write(Colours(&out), blocks...); err != nil {
		t.Fatal(err)
	}

	return out.String()
}

func check(t *testing.T, got, want string) {
	t.Helper()

	if got != want {
		t.Errorf("output:\n%q\nwant:\n%q", got, want)
	}
}

func TestHeadingTextAndNote(t *testing.T) {
	t.Parallel()

	blocks := []Block{Heading("Plan"), Text("a\tb"), Note(Bad, "taito:", "no such target")}

	check(t, plain(t, blocks...), "Plan\na\tb\ntaito: no such target\n")
	check(
		t,
		styled(t, blocks...),
		"\x1b[1mPlan\x1b[m\na\tb\n\x1b[31m✗\x1b[m \x1b[1;31mtaito:\x1b[m no such target\n",
	)
}

func TestFieldsAlignEachGroup(t *testing.T) {
	t.Parallel()

	fields := &Fields{}
	fields.Heading("Taito Go")
	fields.Add("Platform", "darwin/arm64")
	fields.Toned(Bad, "psql", "not found")
	fields.Heading("Plan")
	fields.Add("# Environment", "dev")
	fields.Add("# Port", 5433)

	check(t, plain(t, fields), "Taito Go\n"+
		"Platform  darwin/arm64\n"+
		"psql      not found\n"+
		"Plan\n"+
		"# Environment  dev\n"+
		"# Port         5433\n")
	check(t, styled(t, fields), "\x1b[1mTaito Go\x1b[m\n"+
		"Platform  darwin/arm64\n"+
		"psql      \x1b[31mnot found\x1b[m\n"+
		"\x1b[1mPlan\x1b[m\n"+
		"\x1b[2m# Environment  dev\x1b[m\n"+
		"\x1b[2m# Port         5433\x1b[m\n")
}

func TestTableLeavesTheLastCellOfARowAlone(t *testing.T) {
	t.Parallel()

	table := &Table{Indent: "  ", Tones: []Tone{Muted, Accent}}
	table.Row("1.", "save", "Save the secrets")
	table.Row("2.", "a-step-with-a-long-name")
	table.Row("10.", "wait →", "Wait")

	check(t, plain(t, table), "  1.   save    Save the secrets\n"+
		"  2.   a-step-with-a-long-name\n"+
		"  10.  wait →  Wait\n")
	check(t, styled(t, table), "  \x1b[2m1.\x1b[m   \x1b[36msave\x1b[m    Save the secrets\n"+
		"  \x1b[2m2.\x1b[m   \x1b[36ma-step-with-a-long-name\x1b[m\n"+
		"  \x1b[2m10.\x1b[m  \x1b[36mwait →\x1b[m  Wait\n")
	check(t, plain(t, &Table{}), "")
}

func TestLists(t *testing.T) {
	t.Parallel()

	check(t, plain(t, Bullets("web", "worker")), "• web\n• worker\n")
	check(t, plain(t, Numbered("build", "deploy")), "1. build\n2. deploy\n")
	check(
		t,
		styled(t, Numbered("build", "deploy")),
		"\x1b[2m1.\x1b[m build\n\x1b[2m2.\x1b[m deploy\n",
	)
}

func TestTree(t *testing.T) {
	t.Parallel()

	tree := Tree{Label: "app", Children: []Tree{
		{Label: "web", Children: []Tree{{Label: "client"}, {Label: "server"}}},
		{Label: "database"},
	}}

	check(t, plain(t, tree), "app\n"+
		"├── web\n"+
		"│   ├── client\n"+
		"│   ╰── server\n"+
		"╰── database\n")
}

func TestTableWithBorderLeavesEmptyColumnsOut(t *testing.T) {
	t.Parallel()

	table := &Table{Border: true, Header: []string{"Tool", "Location", "Version", "Notes"}}
	table.Row("git", Good.Render("/usr/bin/git"), "", "")
	table.Row("psql", Bad.Render("not found"), "", "optional")

	check(t, plain(t, table), ""+
		"╭──────┬──────────────┬──────────╮\n"+
		"│ Tool │ Location     │ Notes    │\n"+
		"├──────┼──────────────┼──────────┤\n"+
		"│ git  │ /usr/bin/git │          │\n"+
		"│ psql │ not found    │ optional │\n"+
		"╰──────┴──────────────┴──────────╯\n")
}

func TestTerminal(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	if Terminal(&out) {
		t.Error("a buffer is not a terminal")
	}

	if !Terminal(Colours(&out)) {
		t.Error("a writer that keeps the styles stands for a terminal")
	}
}

func TestFieldsAsATree(t *testing.T) {
	t.Parallel()

	fields := &Fields{Tree: true}
	fields.Heading("Taito Go")
	fields.Add("Platform", "darwin/arm64")
	fields.Toned(Bad, "Config", "not found")

	check(t, plain(t, fields), "Taito Go\n"+
		"├── Platform  darwin/arm64\n"+
		"╰── Config    not found\n")
	check(t, styled(t, fields), "\x1b[1mTaito Go\x1b[m\n"+
		"\x1b[2m├──\x1b[m \x1b[36mPlatform\x1b[m  darwin/arm64\n"+
		"\x1b[2m╰──\x1b[m \x1b[36mConfig\x1b[m    \x1b[31mnot found\x1b[m\n")
}

func TestStatusAndNoteGetAMarkInATerminal(t *testing.T) {
	t.Parallel()

	blocks := []Block{
		Status{Tone: Good, Text: "Valid configuration"},
		Status{Tone: Plain, Text: "No mark"},
		Note(Warn, "taito:", "Docker is not installed"),
	}

	check(t, plain(t, blocks...), "Valid configuration\nNo mark\ntaito: Docker is not installed\n")
	check(t, styled(t, blocks...), "\x1b[32m✓\x1b[m Valid configuration\nNo mark\n"+
		"\x1b[33m▲\x1b[m \x1b[1;33mtaito:\x1b[m Docker is not installed\n")
}

func TestFieldsMuteArrowsInATerminal(t *testing.T) {
	t.Parallel()

	fields := &Fields{}
	fields.Add("Target", "web → server")
	fields.Toned(Bad, "Broken", "a → b")

	check(t, plain(t, fields), "Target  web → server\nBroken  a → b\n")
	check(t, styled(t, fields), "Target  web \x1b[2m→\x1b[m server\nBroken  \x1b[31ma → b\x1b[m\n")
}

func TestUTF8Locale(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		environment map[string]string
		want        bool
	}{
		"not set":          {want: true},
		"utf-8":            {environment: map[string]string{"LANG": "en_US.UTF-8"}, want: true},
		"utf8":             {environment: map[string]string{"LC_CTYPE": "fi_FI.utf8", "LANG": "C"}, want: true},
		"C":                {environment: map[string]string{"LANG": "C"}},
		"another charset":  {environment: map[string]string{"LANG": "en_US.ISO-8859-1"}},
		"LC_ALL overrides": {environment: map[string]string{"LC_ALL": "POSIX", "LANG": "en_US.UTF-8"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := utf8Locale(func(name string) string { return test.environment[name] })

			if got != test.want {
				t.Errorf("utf8Locale = %t, want %t", got, test.want)
			}
		})
	}
}

func TestHelpIsStyledByTheShapeOfItsLines(t *testing.T) {
	t.Parallel()

	help := Help("Usage: taito database ACTION\n" +
		"\n" +
		"Database commands use the clients\nof the database.\n" +
		"\n" +
		"Actions\n" +
		"  connect     Open a client\n" +
		"  dump\n" +
		"      Write a file\n" +
		"\n" +
		"Examples\n" +
		"  # Connect to dev\n" +
		"  taito database connect --env dev app\n" +
		"\n" +
		"Options\n" +
		"  -e, --env string   select an environment\n")

	check(t, plain(t, help), string(help))
	check(t, styled(t, help), "\x1b[1mUsage:\x1b[m taito database ACTION\n"+
		"\n"+
		"Database commands use the clients\nof the database.\n"+
		"\n"+
		"\x1b[1mActions\x1b[m\n"+
		"\x1b[36m  connect\x1b[m     Open a client\n"+
		"\x1b[36m  dump\x1b[m\n"+
		"      Write a file\n"+
		"\n"+
		"\x1b[1mExamples\x1b[m\n"+
		"\x1b[2m  # Connect to dev\x1b[m\n"+
		"  taito database connect --env dev app\n"+
		"\n"+
		"\x1b[1mOptions\x1b[m\n"+
		"\x1b[36m  -e, --env string\x1b[m   select an environment\n")
}

func TestBanner(t *testing.T) {
	t.Parallel()

	check(t, plain(t, Banner{Word: "taito", Plain: "Taito Go"}), "Taito Go\n")
	check(t, plain(t, Banner{Word: "taito"}), "")
	check(t, styled(t, Banner{Word: "it!"}), ""+
		"\x1b[1;32m██  ██████\x1b[m\n"+
		"\x1b[1;32m██    ██\x1b[m\n"+
		"\x1b[1;32m██    ██\x1b[m\n"+
		"\x1b[1;32m██    ██\x1b[m\n"+
		"\x1b[1;32m██    ██\x1b[m\n")
}

// TestLinesFallBackToASCII is not parallel: it replaces getenv, which
// the parallel tests read after it.
func TestLinesFallBackToASCII(t *testing.T) {
	saved := getenv
	getenv = func(name string) string { return map[string]string{"LANG": "C"}[name] }

	t.Cleanup(func() { getenv = saved })

	tree := Tree{Label: "app", Children: []Tree{
		{Label: "web", Children: []Tree{{Label: "client"}, {Label: "server"}}},
		{Label: "database"},
	}}

	check(t, plain(t, tree), "app\n"+
		"|-- web\n"+
		"|   |-- client\n"+
		"|   `-- server\n"+
		"`-- database\n")

	table := &Table{Border: true, Header: []string{"Tool", "Location"}}
	table.Row("git", "/usr/bin/git")

	check(t, plain(t, table), ""+
		"+------+--------------+\n"+
		"| Tool | Location     |\n"+
		"+------+--------------+\n"+
		"| git  | /usr/bin/git |\n"+
		"+------+--------------+\n")

	fields := &Fields{Tree: true}
	fields.Heading("Taito Go")
	fields.Add("Platform", "darwin/arm64")
	fields.Add("Config", "taito.yaml")

	check(t, plain(t, fields), "Taito Go\n|-- Platform  darwin/arm64\n`-- Config    taito.yaml\n")
	check(t, plain(t, Bullets("web")), "* web\n")
}

func TestPlanStepMarksADestructiveStepInATerminal(t *testing.T) {
	t.Parallel()

	step := PlanStep{Directory: "cd /p && ", Command: "terraform destroy", Destructive: true}

	check(t, plain(t, step), "cd /p && terraform destroy\n")
	check(
		t,
		styled(t, step),
		"\x1b[2mcd /p && \x1b[m\x1b[1mterraform\x1b[m destroy  \x1b[33m# removes data\x1b[m\n",
	)
	check(t, styled(t, PlanStep{Command: "terraform plan"}), "\x1b[1mterraform\x1b[m plan\n")
}

// In a terminal a step has its number, the program in bold, the options
// in their colour and its notes below it. Elsewhere it is the command.
func TestPlanStepIsMadeToReadInATerminal(t *testing.T) {
	t.Parallel()

	step := PlanStep{
		Command: "TF_VAR_tag=1 gcloud auth login --no-launch-browser - a-b",
		Number:  2,
		Notes:   []string{"skipped when signed in", "then the quota project"},
	}

	check(t, plain(t, step), "TF_VAR_tag=1 gcloud auth login --no-launch-browser - a-b\n")

	got := styled(t, step)

	for _, want := range []string{
		"\x1b[36m 2. \x1b[m",
		"\x1b[2mTF_VAR_tag=1\x1b[m \x1b[1mgcloud\x1b[m auth login \x1b[35m--no-launch-browser\x1b[m - a-b\n",
		"skipped when signed in\x1b[m\n    \x1b[2m",
		"then the quota project\x1b[m\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the step lacks %q:\n%q", want, got)
		}
	}
}

func TestTraceAndQuestion(t *testing.T) {
	t.Parallel()

	check(t, plain(t, Trace("psql -c 'select 1'")), "+ psql -c 'select 1'\n")
	check(t, styled(t, Trace("ls")), "\x1b[2m+ ls\x1b[m\n")
	check(
		t,
		plain(t, Question{Text: "Drop database app?", Choices: "[y/N]"}),
		"Drop database app? [y/N] ",
	)
	check(
		t,
		styled(t, Question{Text: "Go?", Choices: "[Y/n]"}),
		"\x1b[1mGo?\x1b[m \x1b[2m[Y/n]\x1b[m ",
	)
}

func TestStepLineAndOutcomesShowInATerminalOnly(t *testing.T) {
	blocks := []Block{
		StepLine{Name: "lint", Number: 2, Total: 3, Text: "parallel: client, server"},
		Outcomes{
			{Name: "client", Tone: Bad, Detail: "1.2s"},
			{Name: "docs", Tone: Good, Detail: "400ms"},
		},
	}

	var plain, styled strings.Builder

	for _, block := range blocks {
		plain.WriteString(block.Render(false))
		styled.WriteString(block.Render(true))
	}

	if plain.String() != "" {
		t.Errorf("plain %q", plain.String())
	}

	want := "› lint · step 2 of 3 · parallel: client, server\n  ✗ client  1.2s\n  ✓ docs    400ms\n"

	if got := ansi.Strip(styled.String()); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestLinePrefixHasAColourPerPlace(t *testing.T) {
	first, second := LinePrefix(0, "a", 3), LinePrefix(1, "a", 3)

	if first == second || ansi.Strip(first) != "a   | " {
		t.Errorf("first %q, second %q", first, second)
	}

	if LinePrefix(len(series), "a", 3) != first {
		t.Error("the colours do not start over")
	}
}
