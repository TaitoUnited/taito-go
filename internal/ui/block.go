package ui

import (
	"io"
	"strings"
	"sync"

	"github.com/charmbracelet/colorprofile"
)

// Block is a piece of output: one or more whole lines.
type Block interface {
	// Render returns the lines of the block, styled, each with its line
	// end. In a terminal a block may add what is only for reading, such
	// as symbols.
	Render(terminal bool) string
}

// Write prints blocks to out one after another, with their styles where
// out is a terminal that shows them and without them otherwise. Nothing
// reaches out before every block is rendered.
//
// The first output of the program to a terminal starts with an empty
// line, which sets it apart from the command line above it.
func Write(out io.Writer, blocks ...Block) error {
	var text strings.Builder

	terminal := Terminal(out)

	if _, chosen := out.(*colorprofile.Writer); terminal && !chosen {
		started.Do(func() { text.WriteString("\n") })
	}

	for _, block := range blocks {
		text.WriteString(block.Render(terminal))
	}

	_, err := io.WriteString(Writer(out), text.String())

	return err
}

// started tells that the program has written to a terminal.
var started sync.Once

// Heading is a line that names what follows.
type Heading string

func (heading Heading) Render(bool) string { return Strong.Render(string(heading)) + "\n" }

// Text is a line that is printed as it is. Style parts of it with
// Tone.Render.
type Text string

func (text Text) Render(bool) string { return string(text) + "\n" }

// Status is a line that reports how something stands. In a terminal the
// mark of its tone comes first.
type Status struct {
	Tone Tone
	Text string
}

func (status Status) Render(terminal bool) string {
	return marked(terminal, status.Tone) + status.Text + "\n"
}

// Note returns a message of the program itself, such as an error or a
// warning: prefix in bold and the colour of tone, then message. In a
// terminal the mark of the tone comes first.
func Note(tone Tone, prefix, message string) Block { return note{tone, prefix, message} }

type note struct {
	tone            Tone
	prefix, message string
}

func (note note) Render(terminal bool) string {
	return marked(terminal, note.tone) + note.tone.Prefix(note.prefix) + " " + note.message + "\n"
}

// marked returns the mark of tone and a space in a terminal, if the tone
// has a mark.
func marked(terminal bool, tone Tone) string {
	if mark := tone.Mark(); terminal && mark != "" {
		return mark + " "
	}

	return ""
}
