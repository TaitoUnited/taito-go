package prompt

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"golang.org/x/term"
)

// ErrInterrupted tells that the person pressed Ctrl-C or Ctrl-D at a list
// of choices.
var ErrInterrupted = errors.New("interrupted")

// Choices is a question with a list of choices, of which the person picks
// one.
type Choices struct {
	// Options are the choices; the first is the one that Enter picks.
	Options []string
	// Render draws the list with the choice at cursor marked, as lines
	// without a line break at the end.
	Render func(cursor int) []string
	// Answered draws the question with its answer, in one line.
	Answered func(choice int) string
}

// Select asks the person to pick one of the choices and returns its index.
// On a terminal the arrow keys, j and k move the mark, a digit jumps to
// its choice and Enter picks; the list then gives way to one line with the
// answer. Without a terminal Select prints the list with numbers and reads
// a line: a number, or nothing for the first choice. Input that ends
// before an answer is an error, as nobody chose.
func Select(ctx context.Context, in io.Reader, out io.Writer, choices Choices) (int, error) {
	if len(choices.Options) == 0 {
		return 0, errors.New("no choices")
	}

	if file, ok := in.(*os.File); ok && term.IsTerminal(int(file.Fd())) {
		return selectKeys(ctx, file, out, choices)
	}

	for _, line := range choices.Render(-1) {
		if _, err := fmt.Fprintln(out, line); err != nil {
			return 0, err
		}
	}

	answer, err := ReadLineContext(ctx, in)

	if err != nil && (!errors.Is(err, io.EOF) || strings.TrimSpace(answer) == "") {
		if errors.Is(err, io.EOF) {
			return 0, errors.New("no answer: the input ended")
		}

		return 0, err
	}

	answer = strings.TrimSpace(answer)

	if answer == "" {
		return 0, nil
	}

	number, err := strconv.Atoi(answer)

	if err != nil || number < 1 || number > len(choices.Options) {
		return 0, fmt.Errorf("answer %q: give a number from 1 to %d", answer, len(choices.Options))
	}

	return number - 1, nil
}

// selectKeys is Select on a terminal.
func selectKeys(ctx context.Context, file *os.File, out io.Writer, choices Choices) (int, error) {
	fd := int(file.Fd())
	state, err := term.MakeRaw(fd)

	if err != nil {
		return 0, err
	}

	restore := func() { _ = term.Restore(fd, state) }

	defer restore()

	cursor, drawn := 0, 0

	// draw replaces the lines that the last draw wrote.
	draw := func(lines []string) {
		var text strings.Builder

		if drawn > 0 {
			fmt.Fprintf(&text, "\x1b[%dA", drawn)
		}

		text.WriteString("\r\x1b[J")

		for _, line := range lines {
			text.WriteString(line + "\r\n")
		}

		drawn = len(lines)

		_, _ = io.WriteString(out, text.String())
	}

	draw(choices.Render(cursor))

	for {
		pressed, err := readContext(ctx, func() (string, error) {
			var buffer [8]byte

			n, err := file.Read(buffer[:])

			return string(buffer[:n]), err
		}, restore)

		if err != nil {
			return 0, err
		}

		last := len(choices.Options) - 1

		switch pressed {
		case "\r", "\n":
			draw([]string{choices.Answered(cursor)})

			return cursor, nil
		case "\x03", "\x04":
			draw(nil)

			return 0, ErrInterrupted
		case "\x1b[A", "\x1bOA", "k":
			cursor = (cursor + last) % (last + 1)
		case "\x1b[B", "\x1bOB", "j", "\t":
			cursor = (cursor + 1) % (last + 1)
		default:
			if number, err := strconv.Atoi(pressed); err == nil && number >= 1 &&
				number <= last+1 {
				cursor = number - 1
			}
		}

		draw(choices.Render(cursor))
	}
}
