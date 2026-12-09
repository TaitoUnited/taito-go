package ui

import "strings"

// Table is rows of cells in aligned columns, without borders. The last
// cell of a row ends its line: it is not padded and widens no column, so
// that a long description does not push the columns of other rows apart.
type Table struct {
	// Tones are the styles of the columns; a column without one is Plain.
	Tones []Tone
	// Indent starts every row.
	Indent string

	rows [][]string
}

// Row adds a row of cells.
func (table *Table) Row(cells ...string) { table.rows = append(table.rows, cells) }

func (table *Table) Render() string {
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
			if column < len(table.Tones) {
				cell = table.Tones[column].Render(cell)
			}

			if column < len(row)-1 {
				cell = Pad(cell, widths[column])
			}

			text.WriteString(cell)
		}

		text.WriteString("\n")
	}

	return text.String()
}
