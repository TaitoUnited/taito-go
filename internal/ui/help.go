package ui

import (
	"regexp"
	"strings"
)

// Help is the help text of a command. In a terminal its lines are styled
// by their shape: headings in bold, names and options in the accent
// colour, and the comments of examples muted. Elsewhere it is printed as
// it is.
type Help string

// examplesHeading names the section whose lines are commands to copy.
const examplesHeading = "Examples"

// helpColumns splits an indented line into a name and its description,
// which two or more spaces set apart.
var helpColumns = regexp.MustCompile(`^(  \S(?:.*?\S)?)(\s{2,}\S.*)?$`)

func (help Help) Render(terminal bool) string {
	text := strings.TrimRight(string(help), "\n") + "\n"

	if !terminal {
		return text
	}

	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	section := ""

	for index, line := range lines {
		next := ""

		if index+1 < len(lines) {
			next = lines[index+1]
		}

		switch usage, rest, isUsage := strings.Cut(line, ":"); {
		case line == "":
		case isUsage && usage == "Usage":
			lines[index] = Strong.Render(usage+":") + rest
		// A heading has its section indented below it; the title of
		// the help is its first line.
		case !strings.HasPrefix(line, " ") && (strings.HasPrefix(next, "  ") || index == 0):
			section = line
			lines[index] = Strong.Render(line)
		case strings.HasPrefix(line, "  #"):
			lines[index] = Muted.Render(line)
		case strings.HasPrefix(line, "  ") && !strings.HasPrefix(line, "   ") && section != examplesHeading:
			if parts := helpColumns.FindStringSubmatch(line); parts != nil {
				lines[index] = Accent.Render(parts[1]) + parts[2]
			}
		}
	}

	return strings.Join(lines, "\n") + "\n"
}
