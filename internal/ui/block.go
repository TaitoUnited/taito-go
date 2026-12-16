package ui

import (
	"fmt"
	"io"
	"regexp"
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
// out is a terminal that shows them and without them otherwise. Blocks
// that wrap their text wrap it to the width of the terminal, at most
// MaxWidth, or to MaxWidth where out is not a terminal. Nothing reaches
// out before every block is rendered.
//
// The first output of the program to a terminal starts with an empty
// line, which sets it apart from the command line above it.
func Write(out io.Writer, blocks ...Block) error {
	var text strings.Builder

	terminal := Terminal(out)

	if _, chosen := out.(*colorprofile.Writer); terminal && !chosen {
		started.Do(func() { text.WriteString("\n") })
	}

	width := outputWidth(out)

	for _, block := range blocks {
		text.WriteString(renderBlock(block, terminal, width))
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

// Trace is the line of --verbose that shows a command before it starts:
// a plus sign and the command, shell-quoted. In a terminal it is dimmed,
// so that the output of the command stands out.
type Trace string

func (trace Trace) Render(bool) string { return Muted.Render("+ "+string(trace)) + "\n" }

// PlanStep is the line of a plan that shows a command that the plan would
// run: the change of directory before it, if any, and the command,
// shell-quoted. Outside a terminal that is all, so that the line is valid
// shell. In a terminal the step is made to read: its Number comes first,
// if it has one, the change of directory is dimmed, the program is bold
// and its options are in the colour of options, a Destructive step, which
// removes data, ends in a comment that says so, and the Notes follow the
// step as its branches.
type PlanStep struct {
	Directory, Command string
	Destructive        bool
	// Number is the place of the step among the steps of the plan, from
	// 1, or 0 for a step that is not counted.
	Number int
	// Notes tell what decides whether the step runs, or what it reads.
	Notes []string
}

// assignment is a variable that a command line sets before its program.
var assignment = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)

// commandLine styles the words of a shell-quoted command: the program in
// bold and the options in their colour.
func commandLine(command string) string {
	words := strings.Split(command, " ")
	program := false

	for index, word := range words {
		switch {
		case word == "":
		case !program && assignment.MatchString(word):
			words[index] = Muted.Render(word)
		case !program:
			program = true
			words[index] = Strong.Render(word)
		case strings.HasPrefix(word, "-") && len(word) > 1:
			words[index] = Option.Render(word)
		}
	}

	return strings.Join(words, " ")
}

func (step PlanStep) Render(terminal bool) string {
	if !terminal {
		return step.Directory + step.Command + "\n"
	}

	number := ""

	if step.Number > 0 {
		number = fmt.Sprintf("%2d. ", step.Number)
	}

	line := Accent.Render(number) + Muted.Render(step.Directory) + commandLine(step.Command)

	if step.Destructive {
		line += "  " + Warn.Render("# removes data")
	}

	for index, note := range step.Notes {
		line += "\n" + strings.Repeat(" ", len(number)) +
			Muted.Render(branchLine(index == len(step.Notes)-1)+" "+note)
	}

	return line + "\n"
}

// Question asks the person at the terminal for an answer: the text and
// the choices, if any, such as [y/N]. Unlike the other blocks it does
// not end its line, so that the answer is typed after it.
type Question struct {
	Text, Choices string
	// Mark is a part of Text to set apart in the warning colour, such as
	// the environment that the answer changes.
	Mark string
}

func (question Question) Render(bool) string {
	text := Strong.Render(question.Text) + " "

	if before, after, found := strings.Cut(
		question.Text,
		question.Mark,
	); found &&
		question.Mark != "" {
		text = Strong.Render(before) + Warn.Render(Strong.Render(question.Mark)) +
			Strong.Render(after) + " "
	}

	if question.Choices != "" {
		text += Muted.Render(question.Choices) + " "
	}

	return text
}
