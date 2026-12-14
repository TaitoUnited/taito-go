package bridge

import (
	"bytes"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/ui"
)

func TestWriteLineStylesMessagesOnlyInATerminal(t *testing.T) {
	t.Parallel()

	for _, test := range []struct{ line, plain, styled string }{
		{"ERROR: no zone", "ERROR: no zone\n", "\x1b[31m✗\x1b[m \x1b[1;31mERROR:\x1b[m no zone\n"},
		{"WARNING: not found", "WARNING: not found\n", "\x1b[33m▲\x1b[m \x1b[1;33mWARNING:\x1b[m not found\n"},
		{"taito: no taito.yaml", "taito: no taito.yaml\n", "\x1b[31m✗\x1b[m \x1b[1;31mtaito:\x1b[m no taito.yaml\n"},
		{"Deploying", "Deploying\n", "Deploying\n"},
		// Not through ui.Write, which would remove the escape codes.
		{"ERROR: \x1b[1mstyled by 1.x\x1b[0m", "ERROR: \x1b[1mstyled by 1.x\x1b[0m\n", ""},
	} {
		var plain, styled bytes.Buffer

		writeLine(&plain, test.line)
		writeLine(ui.Colours(&styled), test.line)

		if plain.String() != test.plain {
			t.Errorf("writeLine(%q) = %q, want %q", test.line, plain.String(), test.plain)
		}

		if test.styled != "" && styled.String() != test.styled {
			t.Errorf(
				"writeLine(%q) in a terminal = %q, want %q",
				test.line,
				styled.String(),
				test.styled,
			)
		}
	}
}
