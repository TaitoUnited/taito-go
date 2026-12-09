package ui

import (
	"bytes"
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
	check(t, styled(t, blocks...), "\x1b[1mPlan\x1b[m\na\tb\n\x1b[1;31mtaito:\x1b[m no such target\n")
}

func TestFieldsAlignEachGroup(t *testing.T) {
	t.Parallel()

	fields := &Fields{}
	fields.Heading("Taito CLI")
	fields.Add("Platform", "darwin/arm64")
	fields.Toned(Bad, "psql", "not found")
	fields.Heading("Plan")
	fields.Add("# Environment", "dev")
	fields.Add("# Port", 5433)

	check(t, plain(t, fields), "Taito CLI\n"+
		"Platform  darwin/arm64\n"+
		"psql      not found\n"+
		"Plan\n"+
		"# Environment  dev\n"+
		"# Port         5433\n")
	check(t, styled(t, fields), "\x1b[1mTaito CLI\x1b[m\n"+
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
	check(t, styled(t, Numbered("build", "deploy")), "\x1b[2m1.\x1b[m build\n\x1b[2m2.\x1b[m deploy\n")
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
	fields.Heading("Taito CLI")
	fields.Add("Platform", "darwin/arm64")
	fields.Toned(Bad, "Config", "not found")

	check(t, plain(t, fields), "Taito CLI\n"+
		"├── Platform  darwin/arm64\n"+
		"╰── Config    not found\n")
	check(t, styled(t, fields), "\x1b[1mTaito CLI\x1b[m\n"+
		"\x1b[2m├──\x1b[m Platform  darwin/arm64\n"+
		"\x1b[2m╰──\x1b[m Config    \x1b[31mnot found\x1b[m\n")
}
