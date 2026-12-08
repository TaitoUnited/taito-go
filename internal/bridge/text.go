package bridge

import "strings"

// cutLast slices text around the last separator, like strings.Cut around
// the first one.
func cutLast(text, separator string) (before, after string, found bool) {
	if i := strings.LastIndex(text, separator); i >= 0 {
		return text[:i], text[i+len(separator):], true
	}

	return text, "", false
}

// beforeLast returns text before the last separator, or the whole text
// without a separator.
func beforeLast(text, separator string) (string, bool) {
	before, _, found := cutLast(text, separator)
	return before, found
}

// afterLast returns text after the last separator, or the whole text
// without a separator.
func afterLast(text, separator string) string {
	if _, after, found := cutLast(text, separator); found {
		return after
	}

	return text
}

// singleQuote quotes text for the shell in single quotes, even when it
// needs no quoting.
func singleQuote(text string) string {
	return "'" + strings.ReplaceAll(text, "'", `'\''`) + "'"
}
