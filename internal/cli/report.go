package cli

import (
	"fmt"
	"io"
	"text/tabwriter"
)

// report writes label and value lines with the values aligned in a
// column. Nothing reaches the output before flush.
type report struct{ out *tabwriter.Writer }

func newReport(out io.Writer) report {
	return report{tabwriter.NewWriter(out, 0, 0, 2, ' ', tabwriter.StripEscape)}
}

// line writes label and value. Tabs in them do not start a new column.
func (r report) line(label string, value any) {
	fmt.Fprintf(r.out, "%s\t%s\n", escape(label), escape(fmt.Sprint(value)))
}

// text writes a line that is not part of the column, such as a heading.
func (r report) text(line string) {
	fmt.Fprintf(r.out, "%s\n", escape(line))
}

func (r report) flush() error { return r.out.Flush() }

// escapeMark is the byte tabwriter.Escape. Converting the constant with
// string() would encode it as the two-byte UTF-8 form of U+00FF instead.
var escapeMark = string([]byte{tabwriter.Escape})

// escape keeps tabwriter from treating tabs in text as cell boundaries.
func escape(text string) string {
	return escapeMark + text + escapeMark
}
