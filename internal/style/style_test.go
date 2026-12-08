package style

import "testing"

func TestEchoEscapes(t *testing.T) {
	for input, want := range map[string]string{
		`\x1B[92m[`:     "\x1b[92m[",
		`a\nb\\c`:       "a\nb\\c",
		`\033[0m`:       "\x1b[0m",
		`\q and \x`:     `\q and \x`,
		`trailing \`:    `trailing \`,
		`\\copy my_tbl`: `\copy my_tbl`,
	} {
		if got := EchoEscapes(input); got != want {
			t.Errorf("EchoEscapes(%q) = %q, want %q", input, got, want)
		}
	}
}
