package cli

import (
	"fmt"
	"io"

	"github.com/TaitoUnited/taito-go/internal/ui"
)

// report writes label and value lines with the values aligned in a
// column. Nothing reaches the output before flush.
type report struct {
	out    io.Writer
	fields *ui.Fields
}

func newReport(out io.Writer) report { return report{out: out, fields: &ui.Fields{}} }

// line writes label and value.
func (r report) line(label string, value any) { r.fields.Add(label, value) }

// toned writes label and value, with the value in the style of tone.
func (r report) toned(tone ui.Tone, label string, value any) { r.fields.Toned(tone, label, value) }

// text writes a heading: a line that is not part of the column.
func (r report) text(line string) { r.fields.Heading(line) }

func (r report) flush() error {
	fields := *r.fields
	*r.fields = ui.Fields{}

	return ui.Write(r.out, &fields)
}

// notePrefix starts the messages of taito itself on stderr, which tells
// them from the output of the tools that it runs.
const notePrefix = rootName + ":"

// writeNote prints a message of taito itself: an error (ui.Bad) or a note
// that the command goes on after (ui.Warn).
func writeNote(out io.Writer, tone ui.Tone, format string, args ...any) {
	_ = ui.Write(out, ui.Note(tone, notePrefix, fmt.Sprintf(format, args...)))
}
