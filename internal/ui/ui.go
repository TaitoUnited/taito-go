// Package ui formats what taito itself prints: reports, plans and
// messages. The output of the tools that taito runs is not its business.
//
// A command describes its output as blocks (Heading, Text, Note, Fields,
// Table, Bullets, Numbered and Tree) and prints them with Write. The
// blocks lay the text out, and style it where the output is a terminal
// that shows styles; everywhere else the same text comes out plain. A
// Tone says what a piece of text means, and this package decides how that
// looks, so that commands hold no colours or escape codes.
package ui

import (
	"io"
	"os"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
)

// Tone is the meaning of a piece of text, which decides its style.
type Tone int

const (
	// Plain text has no style.
	Plain Tone = iota
	// Strong text is a heading or a prefix.
	Strong
	// Muted text matters less than the text around it, as a comment does.
	Muted
	// Brand text is the name of the program where it introduces itself.
	Brand
	// Accent text is the name that a line is about.
	Accent
	// Good text reports what is in order.
	Good
	// Warn text reports what may need attention.
	Warn
	// Bad text reports a problem.
	Bad
	// Option text is an option of a command line that is shown, such as
	// --project in a step of a plan.
	Option
	// Link text is an address to open.
	Link
)

// base leaves the text as it is: lipgloss would turn tabs into spaces.
var base = lipgloss.NewStyle().TabWidth(lipgloss.NoTabConversion)

// The colours are those of the terminal's own palette, so that they suit
// its light or dark theme.
var styles = map[Tone]lipgloss.Style{
	Strong: base.Bold(true),
	Muted:  base.Faint(true),
	Brand:  base.Foreground(lipgloss.Green).Bold(true),
	Accent: base.Foreground(lipgloss.Cyan),
	Good:   base.Foreground(lipgloss.Green),
	Warn:   base.Foreground(lipgloss.Yellow),
	Bad:    base.Foreground(lipgloss.Red),
	Option: base.Foreground(lipgloss.Magenta),
	Link:   base.Underline(true),
}

// Render returns text in the style of the tone. Write the result to a
// Writer, which removes the style where it would not show.
func (tone Tone) Render(text string) string {
	style, ok := styles[tone]

	if !ok {
		return text
	}

	return render(style, text)
}

// Prefix returns text in bold and the colour of the tone, as "taito:" of
// an error message is.
func (tone Tone) Prefix(text string) string {
	return render(styles[tone].Bold(true), text)
}

// render styles each line of text by itself: lipgloss would pad the lines
// of a block to the same width.
func render(style lipgloss.Style, text string) string {
	lines := strings.Split(text, "\n")

	for index, line := range lines {
		if line != "" {
			lines[index] = style.Render(line)
		}
	}

	return strings.Join(lines, "\n")
}

// Writer returns a writer to out that keeps the styles of this package
// when out is a terminal that shows them, and removes them otherwise: in
// a pipe or a file, with NO_COLOR set, and in a terminal without colours.
func Writer(out io.Writer) io.Writer {
	if styled, ok := out.(*colorprofile.Writer); ok {
		return styled
	}

	return colorprofile.NewWriter(out, os.Environ())
}

// Terminal reports whether out is a terminal, where a layout made for
// reading, such as a table with borders, suits better than one made for
// other programs. NO_COLOR does not change the answer.
func Terminal(out io.Writer) bool {
	if out == nil {
		return false
	}

	styled, ok := Writer(out).(*colorprofile.Writer)

	return ok && styled.Profile != colorprofile.NoTTY
}

// Colours returns a writer to out that keeps the styles whatever out is,
// for tests of styled output.
func Colours(out io.Writer) io.Writer {
	return &colorprofile.Writer{Forward: out, Profile: colorprofile.ANSI}
}

// Pad returns text followed by the spaces that make it width cells wide.
// The width of text is that of what shows, without its styles.
func Pad(text string, width int) string {
	return text + strings.Repeat(" ", max(0, width-Width(text)))
}

// Width returns the number of terminal cells that text takes, without its
// styles.
func Width(text string) int { return lipgloss.Width(text) }
