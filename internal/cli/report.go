package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/ui"
)

// report writes label and value lines with the values aligned in a
// column, styled where the output is a terminal. Nothing reaches the
// output before flush.
type report struct {
	out  io.Writer
	rows *[]reportRow
}

// reportRow is a label and a value, or a line of text without a column.
type reportRow struct {
	label, value string
	tone         ui.Tone
	column       bool
}

// reportPadding is the number of spaces between the longest label of a
// column and its values.
const reportPadding = 2

func newReport(out io.Writer) report {
	return report{out: ui.Writer(out), rows: &[]reportRow{}}
}

// line writes label and value.
func (r report) line(label string, value any) {
	r.toned(ui.Plain, label, value)
}

// toned writes label and value, with the value in the style of tone.
func (r report) toned(tone ui.Tone, label string, value any) {
	*r.rows = append(*r.rows, reportRow{label: label, value: fmt.Sprint(value), tone: tone, column: true})
}

// text writes a heading: a line that is not part of the column. The lines
// before and after it are aligned separately.
func (r report) text(line string) {
	*r.rows = append(*r.rows, reportRow{label: line})
}

func (r report) flush() error {
	var text strings.Builder

	rows := *r.rows

	for start := 0; start < len(rows); {
		if !rows[start].column {
			text.WriteString(ui.Strong.Render(rows[start].label) + "\n")

			start++

			continue
		}

		end, width := start, 0

		for ; end < len(rows) && rows[end].column; end++ {
			width = max(width, ui.Width(rows[end].label))
		}

		for _, row := range rows[start:end] {
			text.WriteString(row.render(width + reportPadding))
		}

		start = end
	}

	*r.rows = nil

	_, err := io.WriteString(r.out, text.String())

	return err
}

// notePrefix starts the messages of taito itself on stderr, which tells
// them from the output of the tools that it runs.
const notePrefix = "taito:"

// writeNote prints a message of taito itself: an error (ui.Bad) or a note
// that the command goes on after (ui.Warn). The prefix is in the colour
// of the tone where out is a terminal.
func writeNote(out io.Writer, tone ui.Tone, format string, args ...any) {
	_, _ = fmt.Fprintf(ui.Writer(out), "%s %s\n", tone.Prefix(notePrefix), fmt.Sprintf(format, args...))
}

// commentMark starts the labels of the lines that are comments, as in the
// header of a plan that a shell can run.
const commentMark = "# "

// render returns the line of the row, with its label padded to width.
func (row reportRow) render(width int) string {
	label := row.label + strings.Repeat(" ", width-ui.Width(row.label))

	if strings.HasPrefix(row.label, commentMark) {
		return ui.Muted.Render(label+row.value) + "\n"
	}

	return label + row.tone.Render(row.value) + "\n"
}
