package process

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// A tool that repeats its secret input in a diagnostic does not get it
// printed: neither the whole input nor a value inside it.
func TestSecretInputIsRemovedFromDiagnostics(t *testing.T) {
	input := []byte(`{"data":{"TOKEN":"c3VwZXItc2VjcmV0LXZhbHVl"}}`)
	command := New(
		"",
		"sh",
		"-c",
		`cat >&2; echo " and c3VwZXItc2VjcmV0LXZhbHVl again" >&2; exit 3`,
	).
		WithSecretInput(input)

	_, err := Exec{}.Output(context.Background(), command, nil)

	if err == nil || strings.Contains(err.Error(), "c3VwZXItc2VjcmV0") ||
		!strings.Contains(err.Error(), "[secret]") || !strings.Contains(err.Error(), "again") {
		t.Errorf("captured: %v", err)
	}

	var streamed bytes.Buffer

	err = Exec{}.Run(context.Background(), command.WithSecretInput(input), IO{Stderr: &streamed})

	if err == nil || strings.Contains(streamed.String(), "c3VwZXItc2VjcmV0") ||
		!strings.Contains(streamed.String(), "again") {
		t.Errorf("streamed: %v\n%s", err, streamed.String())
	}
}

// Every secret that a command carries is removed from its diagnostics:
// the values that it names and the secrets of its environment.
func TestSecretValuesAndEnvironmentSecretsAreRemoved(t *testing.T) {
	command := New(
		"",
		"sh",
		"-c",
		`echo "refused: $TOKEN and hunter2-value, mode $MODE" >&2; exit 1`,
	)
	command.Secrets = []string{"TOKEN=tok-12345678", "MODE=on"}
	command = command.WithSecretValues([]byte("hunter2-value"))

	var streamed bytes.Buffer

	err := Exec{}.Run(t.Context(), command, IO{Stderr: &streamed})

	if err == nil {
		t.Fatal("the command passed")
	}

	_, captureErr := Exec{}.Output(t.Context(), command, nil)

	for name, text := range map[string]string{
		"streamed": streamed.String(),
		"captured": fmt.Sprintf("%v %s", captureErr, errorStderr(captureErr)),
	} {
		if strings.Contains(text, "tok-12345678") || strings.Contains(text, "hunter2-value") ||
			!strings.Contains(text, "[secret]") {
			t.Errorf("%s diagnostics: %s", name, text)
		}

		// A value too short to tell from ordinary words stays.
		if !strings.Contains(text, "mode on") {
			t.Errorf("%s diagnostics lost the short value: %s", name, text)
		}
	}
}

func errorStderr(err error) string {
	var failure *Error

	if errors.As(err, &failure) {
		return string(failure.Stderr)
	}

	return ""
}

// A password that is also the user name on the command line stays in the
// diagnostics, which name the user; a hidden argument does not.
func TestShownValuesStayInDiagnostics(t *testing.T) {
	command := New("", "psql", "-U", "postgres")
	command.Secrets = []string{"PGPASSWORD=postgres"}

	if got := string(command.redact([]byte(`role "postgres" does not exist`))); got !=
		`role "postgres" does not exist` {
		t.Errorf("shown value: %q", got)
	}

	command = New("", "tool", "--token", "hidden-token")
	command.Secrets = []string{"TOKEN=hidden-token"}
	command.Redact = []string{"hidden-token"}

	if got := string(command.redact([]byte("bad hidden-token"))); got != "bad "+redacted {
		t.Errorf("hidden argument: %q", got)
	}
}

// A program writes in pieces: a secret that is split between two of them,
// at any byte, is removed all the same, and nothing else is lost.
func TestRedactingWriterJoinsASplitSecret(t *testing.T) {
	command := New("", "tool")
	command.Secrets = []string{"PGPASSWORD=privateexample"}

	const text = "error: password privateexample rejected, private data kept\n"

	want := strings.Replace(text, "privateexample", redacted, 1)

	for cut := 0; cut <= len(text); cut++ {
		var out bytes.Buffer

		writer := newRedactingWriter(&out, command)

		for _, piece := range []string{text[:cut], text[cut:]} {
			if count, err := writer.Write([]byte(piece)); err != nil || count != len(piece) {
				t.Fatalf("write %q: %d, %v", piece, count, err)
			}
		}

		writer.flush()

		if out.String() != want {
			t.Errorf("cut at %d: %q", cut, out.String())
		}
	}

	// A byte at a time.
	var out bytes.Buffer

	writer := newRedactingWriter(&out, command)

	for index := range len(text) {
		_, _ = writer.Write([]byte{text[index]})
	}

	writer.flush()

	if out.String() != want {
		t.Errorf("a byte at a time: %q", out.String())
	}

	// What is no start of a secret is written at once: a prompt is not
	// held back.
	out.Reset()

	_, _ = writer.Write([]byte("Enter the value: "))

	if out.String() != "Enter the value: " {
		t.Errorf("held back %q", "Enter the value: "[len(out.String()):])
	}
}

// A child that a signal ended has the status of a shell: 128 and the
// signal, not 255.
func TestStatusOfASignalledChild(t *testing.T) {
	err := Exec{}.Run(context.Background(), New("", "sh", "-c", "kill -TERM $$"), IO{})

	var status ExitStatus

	if !errors.As(StatusOf(err), &status) || status != 143 {
		t.Errorf("status %v (%T)", StatusOf(err), StatusOf(err))
	}
}
