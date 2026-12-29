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

// Without a terminal Select prints the choices with numbers and reads one;
// nothing picks the first, and anything else is an error.
func TestSelectByNumber(t *testing.T) {
	choices := Choices{
		Options:  []string{"first", "second"},
		Render:   func(int) []string { return []string{"Pick", "1. first", "2. second"} },
		Answered: func(int) string { return "" },
	}

	for answer, want := range map[string]int{"2\n": 1, "\n": 0, "1": 0} {
		var out strings.Builder

		got, err := Select(context.Background(), strings.NewReader(answer), &out, choices)

		if err != nil || got != want || !strings.Contains(out.String(), "2. second\n") {
			t.Errorf("%q: %d, %v\n%s", answer, got, err, out.String())
		}
	}

	for _, answer := range []string{"", "3\n", "x\n"} {
		if _, err := Select(
			context.Background(),
			strings.NewReader(answer),
			io.Discard,
			choices,
		); err == nil {
			t.Errorf("%q was accepted", answer)
		}
	}
}

// The keys of one read are taken one by one, and an arrow key that comes
// in parts waits for its rest.
func TestNextKey(t *testing.T) {
	for input, want := range map[string][3]string{
		"j\r":      {"j", "\r", "whole"},
		"\x1b[B\r": {"\x1b[B", "\r", "whole"},
		"\x1b":     {"", "\x1b", ""},
		"\x1b[":    {"", "\x1b[", ""},
		"\x1bOA":   {"\x1bOA", "", "whole"},
		"\x1bx":    {"\x1b", "x", "whole"},
	} {
		key, rest, whole := nextKey(input)

		if key != want[0] || rest != want[1] || whole != (want[2] != "") {
			t.Errorf("%q: got %q, %q, %t", input, key, rest, whole)
		}
	}
}
