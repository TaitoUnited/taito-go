package shortform

import (
	"errors"
	"strings"
)

// Grammar is the grammar of a short form, for messages.
const Grammar = "WORDS[:TARGET][:ENV] [ARG ...]"

// Parsed is the start of a command line read as a short form: the command
// words, and the parts of the address that follows the last of them.
type Parsed struct {
	// Words are the command words, without the address. A hyphenated
	// word stays one word.
	Words []string
	// Address holds the parts after the colons: at most a target and an
	// environment, in either order. Which is which depends on the
	// project, so Parse does not tell.
	Address []string
	// Used is the number of arguments that the words take up.
	Used int
}

// Key identifies the command of the words: see Key.
func (parsed Parsed) Key() string { return Key(parsed.Words) }

// ErrNotShort reports arguments that are not a short form at all.
var ErrNotShort = errors.New("not a short form")

// Parse reads the first count arguments as the words of a command, of
// which the last may have an address, as in "db connect:dev". Only those
// arguments are read: what follows them is left as it is, colons and all.
//
// It fails with ErrNotShort when the arguments cannot be command words: a
// word is an option or "--", is not a name, or has a colon before the
// last word.
func Parse(args []string, count int) (Parsed, error) {
	if count < 1 || len(args) < count {
		return Parsed{}, ErrNotShort
	}

	parsed := Parsed{Used: count}

	for index, argument := range args[:count] {
		word, address, found := strings.Cut(argument, ":")

		if !isWord(word) || found && index < count-1 {
			return Parsed{}, ErrNotShort
		}

		parsed.Words = append(parsed.Words, word)

		if found {
			parsed.Address = strings.Split(address, ":")
		}
	}

	return parsed, nil
}

// CheckAddress reports an address that no project can resolve: an empty
// part, a part that is not a name, or more than two parts.
func CheckAddress(address []string) error {
	for _, part := range address {
		if part == "" {
			return errors.New("the address has an empty part; use " + Grammar)
		}

		if !isWord(part) {
			return errors.New(
				"the address part " + quote(
					part,
				) + " is not a name of a target or an environment; use " + Grammar,
			)
		}
	}

	if len(address) > 2 {
		return errors.New(
			"the address has more than a target and an environment; use " + Grammar,
		)
	}

	return nil
}

func quote(text string) string { return `"` + text + `"` }

// isWord reports whether text can be a command word, a target or an
// environment: letters, digits, and "-", "_" and "." after the first
// character. A path, a URL or an option is none.
func isWord(text string) bool {
	if text == "" {
		return false
	}

	for index, char := range text {
		switch {
		case char >= 'a' && char <= 'z', char >= 'A' && char <= 'Z', char >= '0' && char <= '9':
		case index > 0 && (char == '-' || char == '_' || char == '.'):
		default:
			return false
		}
	}

	return true
}
