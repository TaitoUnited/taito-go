// Package prompt asks the user questions on a terminal.
package prompt

import (
	"bufio"
	"context"
	"errors"
	"io"
	"strings"

	"golang.org/x/term"
)

// Confirm writes question to out and reads a yes or no answer from in. An
// empty answer gives def. Input that ends before an answer gives no, as
// nobody consented. Confirm reads no further than the end of the answer,
// so in can be passed to the next prompt as it is. When ctx is done, such
// as when taito is interrupted, Confirm returns its cause.
func Confirm(
	ctx context.Context,
	in io.Reader,
	out io.Writer,
	question string,
	def bool,
) (bool, error) {
	if _, err := io.WriteString(out, question); err != nil {
		return false, err
	}

	answer, err := ReadLineContext(ctx, in)
	ended := errors.Is(err, io.EOF)

	if err != nil && !ended {
		return false, err
	}

	answer = strings.ToLower(strings.TrimSpace(answer))

	switch {
	case answer == "" && ended:
		return false, nil
	case answer == "":
		return def, nil
	default:
		return answer == "y" || answer == "yes", nil
	}
}

// ReadLine reads up to and including a newline. It reads byte by byte
// unless in buffers, so that it never consumes the next line.
func ReadLine(in io.Reader) (string, error) {
	if buffered, ok := in.(*bufio.Reader); ok {
		return buffered.ReadString('\n')
	}

	var line strings.Builder
	var b [1]byte

	for {
		n, err := in.Read(b[:])

		if n == 1 {
			line.WriteByte(b[0])

			if b[0] == '\n' {
				return line.String(), nil
			}
		}

		if err != nil {
			return line.String(), err
		}
	}
}

// ReadLineContext is ReadLine that returns the cause of ctx once ctx is
// done, such as when taito is interrupted at a prompt. The read then goes
// on in the background, so in must not be read again.
func ReadLineContext(ctx context.Context, in io.Reader) (string, error) {
	return readContext(ctx, func() (string, error) { return ReadLine(in) }, nil)
}

// ReadHidden reads a line from the terminal fd without echoing it. When
// ctx is done, it turns the echo back on and returns the cause of ctx.
func ReadHidden(ctx context.Context, fd int) (string, error) {
	state, err := term.GetState(fd)

	if err != nil {
		return "", err
	}

	read := func() (string, error) {
		value, err := term.ReadPassword(fd)
		return string(value), err
	}

	return readContext(ctx, read, func() { _ = term.Restore(fd, state) })
}

// readContext runs read until it returns or ctx is done, and then runs
// abandon.
func readContext(ctx context.Context, read func() (string, error), abandon func()) (string, error) {
	if ctx.Done() == nil {
		return read()
	}

	type result struct {
		line string
		err  error
	}

	done := make(chan result, 1)

	go func() {
		line, err := read()

		done <- result{line, err}
	}()

	select {
	case read := <-done:
		return read.line, read.err
	case <-ctx.Done():
		if abandon != nil {
			abandon()
		}

		return "", context.Cause(ctx)
	}
}
