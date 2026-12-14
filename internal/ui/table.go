package ui

import (
	"slices"
	"strings"

	"charm.land/lipgloss/v2"
	lipglosstable "charm.land/lipgloss/v2/table"
)

// Table is rows of cells in aligned columns.
//
// Without Border it is made for lines that other programs may read: there
// are no borders, and the last cell of a row ends its line, so it is not
// padded and widens no column. A long description then does not push the
// columns of other rows apart.
//
// With Border it is made for reading in a terminal: a box, with a header
// row if Header is set. A column without text in any row is left out.
type Table struct {
	// Header names the columns of a table with Border.
	Header []string
	// Border draws the table as a box.
	Border bool
	// Tones are the styles of the columns; a column without one is Plain.
	// A cell can also carry a style of its own from Tone.Render.
	Tones []Tone
	// Indent starts every row of a table without Border.
	Indent string

	rows [][]string
}

// Row adds a row of cells.
func (table *Table) Row(cells ...string) { table.rows = append(table.rows, cells) }

func (table *Table) Render(bool) string {
	if table.Border {
		return table.box()
	}

	var widths []int

	for _, row := range table.rows {
		for column, cell := range row[:max(0, len(row)-1)] {
			if column == len(widths) {
				widths = append(widths, 0)
			}

			widths[column] = max(widths[column], Width(cell)+columnGap)
		}
	}

	var text strings.Builder

	for _, row := range table.rows {
		text.WriteString(table.Indent)

		for column, cell := range row {
			cell = table.tone(column).Render(cell)

			if column < len(row)-1 {
				cell = Pad(cell, widths[column])
			}

			text.WriteString(cell)
		}

		text.WriteString("\n")
	}

	return text.String()
}

func (table *Table) tone(column int) Tone {
	if column < len(table.Tones) {
		return table.Tones[column]
	}

	return Plain
}

// box renders the table with borders and its header.
func (table *Table) box() string {
	// The columns that have text in some row.
	var columns []int

	count := len(table.Header)

	for _, row := range table.rows {
		count = max(count, len(row))
	}

	for column := range count {
		if slices.ContainsFunc(
			table.rows,
			func(row []string) bool { return column < len(row) && row[column] != "" },
		) {
			columns = append(columns, column)
		}
	}

	pick := func(row []string, tones bool) []string {
		cells := make([]string, len(columns))

		for index, column := range columns {
			if column < len(row) {
				cells[index] = row[column]
			}

			if tones {
				cells[index] = table.tone(column).Render(cells[index])
			}
		}

		return cells
	}

	cell := base.Padding(0, 1)
	box := lipglosstable.New().
		Border(border()).
		BorderStyle(styles[Muted]).
		StyleFunc(func(row, _ int) lipgloss.Style {
			if row == lipglosstable.HeaderRow {
				return cell.Bold(true)
			}

			return cell
		})

	if len(table.Header) > 0 {
		box.Headers(pick(table.Header, false)...)
	}

	for _, row := range table.rows {
		box.Row(pick(row, true)...)
	}

	return box.String() + "\n"
}

// border is the line of a table with Border: rounded, or ASCII where the
// locale is not UTF-8.
func border() lipgloss.Border {
	if utf8Locale(getenv) {
		return lipgloss.RoundedBorder()
	}

	return lipgloss.ASCIIBorder()
}
