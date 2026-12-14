package generate

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestRandomString(t *testing.T) {
	value, err := Random("string", []string{"37"})

	if err != nil {
		t.Fatal(err)
	}

	symbolCount := 0

	for _, character := range value {
		switch {
		case strings.ContainsRune(symbols, character):
			symbolCount++
		case !strings.ContainsRune(stringAlphabet, character):
			t.Errorf("unexpected character %q", character)
		}
	}

	if len(value) != 37 || symbolCount != 1 {
		t.Fatalf("length = %d, symbols = %d", len(value), symbolCount)
	}
}

func TestRandomWords(t *testing.T) {
	list := words()

	if len(list) != 7772 {
		t.Fatalf("word list contains %d words", len(list))
	}

	value, err := Random("words", nil)

	if err != nil {
		t.Fatal(err)
	}

	parts := strings.Split(value, "-")

	if len(parts) != 6 {
		t.Fatalf("passphrase contains %d words", len(parts))
	}

	for _, part := range parts {
		if !slices.Contains(list, part) {
			t.Errorf("word %q is outside the list", part)
		}
	}
}

func TestRandomUUID(t *testing.T) {
	value, err := Random("uuid", nil)
	valid := regexp.MustCompile(
		`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`,
	)

	if err != nil || !valid.MatchString(value) {
		t.Fatalf("UUID = %q, error %v", value, err)
	}
}

func TestRejectInvalidRandomCount(t *testing.T) {
	for _, arguments := range [][]string{{"0"}, {"-1"}, {"NaN"}, {"999999999"}, {"6", "extra"}} {
		if _, err := Random("words", arguments); err == nil {
			t.Errorf("accepted %v", arguments)
		}
	}
}
