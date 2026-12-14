package bridge

import (
	"fmt"
	"io"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/cliname"
	"github.com/TaitoUnited/taito-go/internal/ui"
)

// messagePrefixes are the prefixes of the messages of the compatibility
// runtime and its steps, as Taito CLI 1.x wrote them, with their tones.
var messagePrefixes = []struct {
	prefix string
	tone   ui.Tone
}{
	{"ERROR:", ui.Bad},
	{"WARNING:", ui.Warn},
	{"taito:", ui.Bad},
	{cliname.Command + ":", ui.Bad},
}

// writeLine prints line and a line end to out. A message that starts with
// ERROR:, WARNING:, taito: or taito-go: is printed as a ui.Note, which marks and
// styles it in a terminal; elsewhere the text is the same. A line with
// escape codes of its own, such as the 1.x note styles, is printed as it
// is, so that they reach the output unchanged.
func writeLine(out io.Writer, line string) {
	for _, message := range messagePrefixes {
		if rest, found := strings.CutPrefix(
			line,
			message.prefix+" ",
		); found &&
			!strings.Contains(line, "\x1b") {
			_ = ui.Write(out, ui.Note(message.tone, message.prefix, rest))
			return
		}
	}

	_, _ = fmt.Fprintln(out, line)
}
