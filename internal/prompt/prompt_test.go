package prompt

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestConfirm(t *testing.T) {
	for _, test := range []struct {
		input string
		def   bool
		want  bool
	}{
		{"y\n", false, true},
		{"YES\n", false, true},
		{"n\n", true, false},
		{"\n", true, true},
		{"\n", false, false},
		{"", true, false},
		{"y", false, true},
		{"maybe\n", true, false},
	} {
		var out bytes.Buffer

		got, err := Confirm(
			context.Background(),
			strings.NewReader(test.input),
			&out,
			"Go? ",
			test.def,
		)

		if err != nil || got != test.want || out.String() != "Go? " {
			t.Errorf("Confirm(%q, %v) = %v, %v (%q)", test.input, test.def, got, err, out.String())
		}
	}
}

func TestConfirmLeavesTheNextAnswer(t *testing.T) {
	in := strings.NewReader("y\nn\n")
	first, _ := Confirm(context.Background(), in, &bytes.Buffer{}, "", false)
	second, _ := Confirm(context.Background(), in, &bytes.Buffer{}, "", true)

	if !first || second {
		t.Fatalf("answers %v, %v", first, second)
	}
}

func TestReadLineContextReturnsTheCauseWhenCancelled(t *testing.T) {
	reader, writer := io.Pipe()

	defer writer.Close()

	cause := errors.New("interrupted")
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(cause)

	if line, err := ReadLineContext(ctx, reader); line != "" || !errors.Is(err, cause) {
		t.Fatalf("read %q, %v", line, err)
	}
}
