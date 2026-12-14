package process

import (
	"bytes"
	"context"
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
