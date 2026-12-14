package ui

import (
	"io"
	"strings"

	"github.com/charmbracelet/colorprofile"
	"golang.org/x/term"
)

// MaxWidth is the widest that blocks wrap text to, also in a wider
// terminal, as longer lines are hard to read. Where the output is not a
// terminal, they wrap to it too, so that the text is the same wherever it
// goes.
const MaxWidth = 100

// minWidth is the narrowest that blocks wrap text to, however narrow the
// terminal.
const minWidth = 40

// fitted is a block that wraps its text to a width.
type fitted interface {
	// fit returns the lines of the block, as Render does, wrapped to width.
	fit(terminal bool, width int) string
}

// renderBlock returns the lines of block, wrapped to width if the block wraps.
func renderBlock(block Block, terminal bool, width int) string {
	if fitted, ok := block.(fitted); ok {
		return fitted.fit(terminal, width)
	}

	return block.Render(terminal)
}

// outputWidth is the width that Write wraps text to on out: that of the
// terminal, from minWidth to MaxWidth, or MaxWidth where out is not one.
func outputWidth(out io.Writer) int {
	for {
		styled, ok := out.(*colorprofile.Writer)

		if !ok {
			break
		}

		out = styled.Forward
	}

	file, ok := out.(interface{ Fd() uintptr })

	if !ok || !term.IsTerminal(int(file.Fd())) {
		return MaxWidth
	}

	width, _, err := term.GetSize(int(file.Fd()))

	if err != nil || width <= 0 {
		return MaxWidth
	}

	return min(max(width, minWidth), MaxWidth)
}

// wrap breaks text into lines of at most width cells at its spaces. A
// word wider than width, such as a long address, gets a line of its own
// and is not broken. Each line of text wraps by itself, and an empty line
// stays.
func wrap(text string, width int) []string {
	var lines []string

	for paragraph := range strings.SplitSeq(text, "\n") {
		line := ""

		for _, word := range strings.Fields(paragraph) {
			switch {
			case line == "":
				line = word
			case Width(line)+1+Width(word) <= width:
				line += " " + word
			default:
				lines = append(lines, line)
				line = word
			}
		}

		lines = append(lines, line)
	}

	return lines
}

// Paragraph is text that wraps to the width of the output, in the style
// of Tone, with Indent spaces before each line. A line break in Text
// starts a new line.
type Paragraph struct {
	Text   string
	Tone   Tone
	Indent int
}

func (paragraph Paragraph) Render(terminal bool) string {
	return paragraph.fit(terminal, MaxWidth)
}

func (paragraph Paragraph) fit(_ bool, width int) string {
	var text strings.Builder

	indent := strings.Repeat(" ", paragraph.Indent)

	for _, line := range wrap(paragraph.Text, max(width-paragraph.Indent, 1)) {
		if line != "" {
			text.WriteString(indent + paragraph.Tone.Render(line))
		}

		text.WriteString("\n")
	}

	return text.String()
}

// Entries are items that each have a title and paragraphs below it, such
// as the notes of a report. A bullet starts each title; in a terminal it
// is the mark of Tone, if the tone has one. The paragraphs wrap to the
// width of the output, indented below the title.
type Entries struct {
	Tone  Tone
	Items []Entry
}

// Entry is an item of Entries.
type Entry struct {
	Title string
	Body  []Paragraph
}

func (entries Entries) Render(terminal bool) string { return entries.fit(terminal, MaxWidth) }

func (entries Entries) fit(terminal bool, width int) string {
	var text strings.Builder

	mark := Muted.Render(Bullet())

	if terminal && entries.Tone.Mark() != "" {
		mark = entries.Tone.Mark()
	}

	indent := Width(mark) + 1

	for _, item := range entries.Items {
		for index, line := range wrap(item.Title, max(width-indent, 1)) {
			if index == 0 {
				text.WriteString(mark + " ")
			} else {
				text.WriteString(strings.Repeat(" ", indent))
			}

			text.WriteString(Strong.Render(line) + "\n")
		}

		for _, paragraph := range item.Body {
			paragraph.Indent += indent
			text.WriteString(paragraph.fit(terminal, width))
		}
	}

	return text.String()
}
