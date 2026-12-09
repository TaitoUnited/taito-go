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

// The branch lines of a tree: of an item that others follow, and of the
// last one.
const (
	branchMiddle = "├──"
	branchLast   = "╰──"
)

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

func (fields *Fields) Render(terminal bool) string {
	var text strings.Builder

	rows := fields.rows

	for start := 0; start < len(rows); {
		if rows[start].heading {
			text.WriteString(Heading(rows[start].label).Render(terminal))

			start++

			continue
		}

		end, width := start, 0

		for ; end < len(rows) && !rows[end].heading; end++ {
			width = max(width, Width(rows[end].label))
		}

		for index, row := range rows[start:end] {
			label := Pad(row.label, width+columnGap)

			if fields.Tree {
				branch := branchMiddle

				if index == end-start-1 {
					branch = branchLast
				}

				text.WriteString(Muted.Render(branch) + " " + Pad(Accent.Render(row.label), width+columnGap) + row.tone.Render(arrows(terminal, row.tone, row.value)) + "\n")

				continue
			}

			if strings.HasPrefix(row.label, commentMark) {
				text.WriteString(Muted.Render(label+row.value) + "\n")
			} else {
				text.WriteString(label + row.tone.Render(arrows(terminal, row.tone, row.value)) + "\n")
			}
		}

		start = end
	}

	return text.String()
}
