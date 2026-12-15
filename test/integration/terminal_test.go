//go:build integration

package integration

import (
	"bytes"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/creack/pty"
)

// terminal runs taito in the project on a pseudo-terminal, types each
// line once the output shows the text it waits for, and returns what the
// terminal showed. A command with a terminal, such as a shell, behaves
// there as it does for a person.
func (p *project) terminal(t *testing.T, steps [][2]string, args ...string) string {
	t.Helper()

	cmd := p.command(args...)
	cmd.Env = append(cmd.Env, "TERM=xterm")

	console, err := pty.Start(cmd)

	if err != nil {
		t.Fatalf("taito %s on a terminal: %v", strings.Join(args, " "), err)
	}

	var shown output

	read := make(chan struct{})

	go func() {
		// The read fails when the command closes the terminal.
		_, _ = io.Copy(&shown, console)

		close(read)
	}()

	text := func() string {
		shown.mutex.Lock()
		defer shown.mutex.Unlock()

		return ansi.ReplaceAllString(shown.data.String(), "")
	}

	report := func(problem string) {
		t.Helper()

		_ = cmd.Process.Kill()
		_ = console.Close()

		t.Fatalf("taito %s on a terminal: %s\n%s", strings.Join(args, " "), problem, text())
	}

	for _, step := range steps {
		wait, line := step[0], step[1]

		for deadline := time.Now().Add(60 * time.Second); !strings.Contains(text(), wait); {
			if time.Now().After(deadline) {
				report("no " + wait + " before typing " + line)
			}

			time.Sleep(100 * time.Millisecond)
		}

		if _, err := console.Write([]byte(line + "\n")); err != nil {
			report(err.Error())
		}
	}

	exited := make(chan error, 1)

	go func() { exited <- cmd.Wait() }()

	select {
	case err := <-exited:
		_ = console.Close()

		<-read

		if err != nil {
			t.Fatalf("taito %s on a terminal: %v\n%s", strings.Join(args, " "), err, text())
		}
	case <-time.After(60 * time.Second):
		report("it did not end")
	}

	return string(bytes.TrimSpace([]byte(text())))
}
