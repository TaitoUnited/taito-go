package ui

import (
	"bytes"
	"slices"
	"strings"
	"testing"
)

// narrow returns what block prints outside a terminal, wrapped to width.
func narrow(t *testing.T, block Block, width int) string {
	t.Helper()

	var out bytes.Buffer

	if _, err := Writer(&out).Write([]byte(block.(fitted).fit(false, width))); err != nil {
		t.Fatal(err)
	}

	return out.String()
}

func TestWrapKeepsLongWords(t *testing.T) {
	t.Parallel()

	got := wrap("See https://example.com/a/very/long/address for more\n\nnext", 12)
	want := []string{"See", "https://example.com/a/very/long/address", "for more", "", "next"}

	if !slices.Equal(got, want) {
		t.Errorf("wrap: %q, want %q", got, want)
	}
}

func TestOutputWidthOutsideATerminal(t *testing.T) {
	t.Parallel()

	if width := outputWidth(Colours(&bytes.Buffer{})); width != MaxWidth {
		t.Errorf("width %d, want %d", width, MaxWidth)
	}
}

func TestParagraphWrapsAtItsIndent(t *testing.T) {
	t.Parallel()

	paragraph := Paragraph{Text: "one two three four", Tone: Muted, Indent: 2}

	check(t, narrow(t, paragraph, 11), "  one two\n  three\n  four\n")
	check(t, styled(t, Paragraph{Text: "one", Tone: Muted}), "\x1b[2mone\x1b[m\n")
}

func TestEntriesMarkTheirTitles(t *testing.T) {
	t.Parallel()

	entries := Entries{Tone: Warn, Items: []Entry{{
		Title: "sections",
		Body:  []Paragraph{{Text: "Add images by hand."}, {Text: "https://example.com/guide"}},
	}}}

	check(
		t,
		narrow(t, entries, 14),
		"• sections\n  Add images\n  by hand.\n  https://example.com/guide\n",
	)
	check(
		t,
		styled(t, entries),
		"\x1b[33m▲\x1b[m \x1b[1msections\x1b[m\n  Add images by hand.\n  https://example.com/guide\n",
	)
}

func TestFieldsWrapValuesAtTheirColumn(t *testing.T) {
	t.Parallel()

	fields := &Fields{Wrap: true}
	fields.Add("name", "one two three\nfour")
	fields.Add("a.label.that.is.too.wide", "five")

	check(t, narrow(t, fields, 20), "name  one two three\n"+
		"      four\n"+
		"a.label.that.is.too.wide\n"+
		"      five\n")

	tree := &Fields{Wrap: true, Tree: true}
	tree.Add("name", "one two three")
	tree.Add("b", "four")

	check(t, narrow(t, tree, 18), "├── name  one two\n"+
		"│         three\n"+
		"╰── b     four\n")
}

func TestListsWrapTheirItems(t *testing.T) {
	t.Parallel()

	check(t, narrow(t, Numbered("one two three", "four"), 12),
		"1. one two\n   three\n2. four\n")

	// Without a width, an item fits MaxWidth.
	long := strings.Repeat("word ", 30)

	for line := range strings.SplitSeq(Bullets(long).Render(false), "\n") {
		if Width(line) > MaxWidth {
			t.Errorf("line of %d cells: %q", Width(line), line)
		}
	}
}
