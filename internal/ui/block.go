package ui

import (
	"io"
	"strings"
)

// Block is a piece of output: one or more whole lines.
type Block interface {
	// Render returns the lines of the block, styled, each with its line
	// end.
	Render() string
}

// Write prints blocks to out one after another, with their styles where
// out is a terminal that shows them and without them otherwise. Nothing
// reaches out before every block is rendered.
func Write(out io.Writer, blocks ...Block) error {
	var text strings.Builder

	for _, block := range blocks {
		text.WriteString(block.Render())
	}

	_, err := io.WriteString(Writer(out), text.String())

	return err
}

// Heading is a line that names what follows.
type Heading string

func (heading Heading) Render() string { return Strong.Render(string(heading)) + "\n" }

// Text is a line that is printed as it is. Style parts of it with
// Tone.Render.
type Text string

func (text Text) Render() string { return string(text) + "\n" }

// Note returns a message of the program itself, such as an error or a
// warning: prefix in bold and the colour of tone, then message.
func Note(tone Tone, prefix, message string) Block {
	return Text(tone.Prefix(prefix) + " " + message)
}
