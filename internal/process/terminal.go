package process

import (
	"io"
	"os"

	"golang.org/x/term"
)

// IsTerminal reports whether stream is a terminal. Streams that are not
// files, such as buffers, are never terminals.
func IsTerminal(stream any) bool {
	file, ok := stream.(interface{ Fd() uintptr })
	return ok && term.IsTerminal(int(file.Fd()))
}

// Interactive reports whether both stdin and out are terminals, so that a
// child process can be given a TTY.
func Interactive(out io.Writer) bool {
	return IsTerminal(os.Stdin) && IsTerminal(out)
}
