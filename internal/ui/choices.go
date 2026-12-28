package ui

import (
	"io"
	"regexp"
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"
)

// Cursor marks the choice of a list that Enter picks.
func Cursor() string { return symbol("❯", ">") }

// asking starts the line of a question that waits for its answer.
func asking() string { return Accent.Prefix("?") + " " }

// Ask is a question of a flow of several, whose answer is typed after it:
// a mark, the text and the answer that Enter gives, if any. Like Question
// it does not end its line.
type Ask struct {
	Text string
	// Default is the answer of an empty line.
	Default string
}

func (ask Ask) Render(bool) string {
	text := asking() + Strong.Render(ask.Text) + " "

	if ask.Default != "" {
		text += Muted.Render("("+ask.Default+")") + " "
	}

	return text
}

// ChoiceLines are the lines of a question with a list of choices: the
// question, then a line for each choice, with the one at cursor marked.
// With a cursor of -1 the choices have numbers instead, for a person who
// answers with a number.
func ChoiceLines(question string, options []string, cursor int) []string {
	title := asking() + Strong.Render(question)

	if cursor >= 0 {
		title += "  " + Muted.Render(symbol("↑↓", "arrows")+" to move, Enter to pick")
	}

	lines := []string{title}

	for index, option := range options {
		switch {
		case cursor < 0:
			lines = append(lines, "  "+Muted.Render(strconv.Itoa(index+1)+".")+" "+option)
		case index == cursor:
			lines = append(lines, "  "+Accent.Render(Cursor()+" "+option))
		default:
			lines = append(lines, "    "+option)
		}
	}

	if cursor < 0 {
		lines = append(lines, "  "+Strong.Render("Number")+" "+Muted.Render("(1)")+" ")
	}

	return lines
}

// Answered is the line of a question that has its answer.
func Answered(question, answer string) string {
	return Good.Mark() + " " + Muted.Render(question) + "  " + Accent.Render(answer)
}

// Reanswer replaces the line that the cursor of the terminal out has just
// left, a question with the answer as it was typed, with Answered. It
// suits an answer that fits the line.
func Reanswer(out io.Writer, question, answer string) error {
	_, err := io.WriteString(Writer(out), "\x1b[1A\r\x1b[2K"+Answered(question, answer)+"\n")

	return err
}

// Box is text that is shown as it is written to a file, such as lines of
// YAML: under its title, and in a terminal inside a border.
type Box struct {
	Title, Text string
	// YAML shows the keys of the text in the accent colour.
	YAML bool
}

// yamlKey matches the key of a line of block YAML.
var yamlKey = regexp.MustCompile(`^(\s*(?:- )?)([^\s#:][^#:]*)(:)(\s.*|)$`)

func (box Box) Render(terminal bool) string {
	text := strings.TrimRight(dedent(box.Text), "\n")

	if !terminal {
		return Strong.Render(box.Title) + "\n  " + strings.ReplaceAll(text, "\n", "\n  ") + "\n"
	}

	if box.YAML {
		lines := strings.Split(text, "\n")

		for index, line := range lines {
			if parts := yamlKey.FindStringSubmatch(line); parts != nil {
				lines[index] = parts[1] + Accent.Render(
					parts[2],
				) + Muted.Render(
					parts[3],
				) + parts[4]
			}
		}

		text = strings.Join(lines, "\n")
	}

	border := base.Border(lipgloss.RoundedBorder()).
		BorderForeground(lipgloss.BrightBlack).
		Padding(0, 1)

	return Strong.Render(box.Title) + "\n" + border.Render(text) + "\n"
}

// dedent removes the indentation that every line of text has.
func dedent(text string) string {
	lines := strings.Split(text, "\n")
	shared := -1

	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}

		if indent := len(line) - len(strings.TrimLeft(line, " ")); shared < 0 || indent < shared {
			shared = indent
		}
	}

	for index, line := range lines {
		if len(line) >= shared && shared > 0 {
			lines[index] = line[shared:]
		}
	}

	return strings.Join(lines, "\n")
}
