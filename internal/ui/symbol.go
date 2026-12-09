package ui

import (
	"os"
	"strings"
)

// The symbols that decorate output in a terminal. Each has one meaning,
// and none carries it alone: the text next to it says the same.
//
// Arrow points from a name to what it stands for.
func Arrow() string { return symbol("→", "->") }

// Pointer starts the line of a step that begins.
func Pointer() string { return symbol("›", ">") }

// Bullet starts an item of a list.
func Bullet() string { return symbol("•", "*") }

// Mark returns the symbol of the tone in its colour: a check mark for
// Good, a triangle for Warn and a cross for Bad. Other tones have none.
func (tone Tone) Mark() string {
	switch tone {
	case Good:
		return tone.Render(symbol("✓", "ok"))
	case Warn:
		return tone.Render(symbol("▲", "!"))
	case Bad:
		return tone.Render(symbol("✗", "x"))
	default:
		return ""
	}
}

// symbol returns unicode, or ascii where the locale of the terminal is
// not UTF-8.
func symbol(unicode, ascii string) string {
	if utf8Locale(getenv) {
		return unicode
	}

	return ascii
}

// getenv reads the environment of the program.
var getenv = os.Getenv

// utf8Locale reports whether the terminal shows UTF-8. A locale that is
// not set says nothing, and terminals without UTF-8 are rare, so only a
// locale that names another character set, or none, as C and POSIX do,
// counts against it.
func utf8Locale(getenv func(string) string) bool {
	for _, name := range []string{"LC_ALL", "LC_CTYPE", "LANG"} {
		if locale := strings.ToLower(getenv(name)); locale != "" {
			return strings.Contains(locale, "utf-8") || strings.Contains(locale, "utf8")
		}
	}

	return true
}
