package ui

import (
	"fmt"
	"strings"
)

// Fields is a list of labels and values, with the values aligned in a
// column. A heading ends the column: the fields after it are aligned by
// themselves.
type Fields struct {
	// Tree draws the fields as the branches of the heading above them,
	// with the labels in the accent colour, for reading in a terminal.
	Tree bool
	// Wrap wraps the values to the width of the output, each line at the
	// column of the values; a line break in a value starts a new line. A
	// label wider than two fifths of the width does not widen the column:
	// it gets lines of its own, with its value below it.
	Wrap bool

	rows []field
}

type field struct {
	label, value string
	tone         Tone
	heading      bool
}

// columnGap is the number of spaces between the columns of Fields and
// Table.
const columnGap = 2

// commentMark starts the labels of fields that are comments, as in the
// header of a plan that a shell can run. Such a field is muted as a whole.
const commentMark = "# "

// Add adds a label and its value.
func (fields *Fields) Add(label string, value any) { fields.Toned(Plain, label, value) }

// Toned adds a label and its value, with the value in the style of tone.
func (fields *Fields) Toned(tone Tone, label string, value any) {
	fields.rows = append(fields.rows, field{label: label, value: fmt.Sprint(value), tone: tone})
}

// Heading adds a heading line.
func (fields *Fields) Heading(text string) {
	fields.rows = append(fields.rows, field{label: text, heading: true})
}

// plainArrow is how commands write that a name stands for something.
const plainArrow = " → "

// arrows mutes the arrows of a value without a tone in a terminal.
func arrows(terminal bool, tone Tone, value string) string {
	if !terminal || tone != Plain {
		return value
	}

	return strings.ReplaceAll(value, plainArrow, " "+Muted.Render(Arrow())+" ")
}

// Empty reports whether nothing was added.
func (fields *Fields) Empty() bool { return len(fields.rows) == 0 }

func (fields *Fields) Render(terminal bool) string { return fields.fit(terminal, MaxWidth) }

// labelShare is the share of the width, in fifths, that the labels of
// Fields with Wrap take at most; a wider label gets lines of its own.
const labelShare = 2

func (fields *Fields) fit(terminal bool, width int) string {
	var text strings.Builder

	rows := fields.rows

	for start := 0; start < len(rows); {
		if rows[start].heading {
			text.WriteString(Heading(rows[start].label).Render(terminal))

			start++

			continue
		}

		end, column := start, 0

		for ; end < len(rows) && !rows[end].heading; end++ {
			if label := Width(rows[end].label); !fields.Wrap || label <= width*labelShare/5 {
				column = max(column, label)
			}
		}

		column += columnGap

		for index, row := range rows[start:end] {
			last := index == end-start-1

			if fields.Wrap {
				text.WriteString(fields.wrapped(terminal, width, column, last, row))
			} else {
				text.WriteString(fields.line(terminal, column, last, row))
			}
		}

		start = end
	}

	return text.String()
}

// line renders a field on one line, with its value at column.
func (fields *Fields) line(terminal bool, column int, last bool, row field) string {
	if fields.Tree {
		return Muted.Render(branchLine(last)) + " " + Pad(Accent.Render(row.label), column) +
			row.tone.Render(arrows(terminal, row.tone, row.value)) + "\n"
	}

	label := Pad(row.label, column)

	if strings.HasPrefix(row.label, commentMark) {
		return Muted.Render(label+row.value) + "\n"
	}

	return label + row.tone.Render(arrows(terminal, row.tone, row.value)) + "\n"
}

// wrapped renders a field of Fields with Wrap: its value wrapped at
// column, or below its label if the label is wider than the column.
func (fields *Fields) wrapped(terminal bool, width, column int, last bool, row field) string {
	// first starts the first line of the field, and next the others.
	first, next := "", ""

	if fields.Tree {
		first = Muted.Render(branchLine(last)) + " "
		next = Muted.Render(symbol("│", "|")) + "   "

		if last {
			next = "    "
		}
	}

	label, value := Plain, row.tone

	switch {
	case fields.Tree:
		label = Accent
	case strings.HasPrefix(row.label, commentMark):
		label, value = Muted, Muted
	}

	var lines []string

	labels := []string{row.label}

	if Width(row.label) >= column {
		labels = wrap(row.label, max(width-Width(first), 1))
	}

	for index, line := range labels {
		if index < len(labels)-1 || Width(row.label) >= column {
			lines = append(lines, label.Render(line))
		} else {
			lines = append(lines, Pad(label.Render(line), column))
		}
	}

	values := wrap(row.value, max(width-Width(first)-column, 1))
	indent := strings.Repeat(" ", column)

	for index, line := range values {
		line = value.Render(arrows(terminal, row.tone, line))

		if index == 0 && Width(row.label) < column {
			lines[len(lines)-1] += line
		} else {
			lines = append(lines, indent+line)
		}
	}

	var text strings.Builder

	for index, line := range lines {
		prefix := next

		if index == 0 {
			prefix = first
		}

		text.WriteString(strings.TrimRight(prefix+line, " ") + "\n")
	}

	return text.String()
}
