package ui

import (
	"bytes"
	"fmt"
	"testing"
)

func TestRenderStylesEachLine(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		tone Tone
		text string
		want string
	}{
		"plain":  {tone: Plain, text: "a\tb", want: "a\tb"},
		"bad":    {tone: Bad, text: "missing", want: "\x1b[31mmissing\x1b[m"},
		"strong": {tone: Strong, text: "Taito CLI", want: "\x1b[1mTaito CLI\x1b[m"},
		"tab":    {tone: Good, text: "a\tb", want: "\x1b[32ma\tb\x1b[m"},
		"lines":  {tone: Warn, text: "one\n\nthree", want: "\x1b[33mone\x1b[m\n\n\x1b[33mthree\x1b[m"},
		"empty":  {tone: Muted, text: "", want: ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if got := test.tone.Render(test.text); got != test.want {
				t.Errorf("Render(%q) = %q, want %q", test.text, got, test.want)
			}
		})
	}
}

func TestPrefixIsBold(t *testing.T) {
	t.Parallel()

	if got, want := Bad.Prefix("taito:"), "\x1b[1;31mtaito:\x1b[m"; got != want {
		t.Errorf("Prefix = %q, want %q", got, want)
	}
}

func TestWidthIgnoresStyles(t *testing.T) {
	t.Parallel()

	if got := Width(Good.Render("found →")); got != 7 {
		t.Errorf("Width = %d, want 7", got)
	}
}

// A buffer is not a terminal, as a pipe and a file are not.
func TestWriterRemovesStylesOutsideATerminal(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	fmt.Fprintln(Writer(&out), Bad.Prefix("taito:"), Muted.Render("# note"))

	if got, want := out.String(), "taito: # note\n"; got != want {
		t.Errorf("output = %q, want %q", got, want)
	}
}

func TestStylesReachATerminalWithColours(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	// Writer leaves a writer that already decides about styles as it is.
	fmt.Fprint(Writer(Colours(&out)), Good.Render("found"))

	if got, want := out.String(), "\x1b[32mfound\x1b[m"; got != want {
		t.Errorf("output = %q, want %q", got, want)
	}
}
