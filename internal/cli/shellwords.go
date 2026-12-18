package cli

import "strings"

// shellCommand is one simple command of a shell command line: its words,
// after the assignments that precede them.
type shellCommand struct {
	// assignments are the NAME=value words before the command.
	assignments []string
	words       []string
	// unclear tells that the shell would change the words in a way that
	// is not known here: a variable, a substitution, a redirection, a
	// group or a pattern.
	unclear bool
}

// splitShell splits a shell command line into its simple commands, at
// &&, ||, ;, |, & and newlines. It knows quotes and backslashes, and marks
// the commands that have what it does not interpret.
func splitShell(line string) []shellCommand {
	var (
		commands []shellCommand
		current  shellCommand
		word     strings.Builder
		inWord   bool
	)

	endWord := func() {
		if !inWord {
			return
		}

		text := word.String()

		if name, _, found := strings.Cut(text, "="); found && len(current.words) == 0 &&
			environmentName(name) {
			current.assignments = append(current.assignments, text)
		} else {
			current.words = append(current.words, text)
		}

		word.Reset()

		inWord = false
	}

	endCommand := func() {
		endWord()

		if len(current.words) > 0 || len(current.assignments) > 0 || current.unclear {
			commands = append(commands, current)
		}

		current = shellCommand{}
	}

	runes := []rune(line)

	for index := 0; index < len(runes); index++ {
		switch char := runes[index]; char {
		case ' ', '\t':
			endWord()
		case '\n', ';', '&', '|':
			endCommand()
		case '\\':
			if index+1 < len(runes) {
				index++

				// A backslash before a newline continues the line.
				if runes[index] != '\n' {
					word.WriteRune(runes[index])

					inWord = true
				}
			}
		case '\'':
			inWord = true

			for index++; index < len(runes) && runes[index] != '\''; index++ {
				word.WriteRune(runes[index])
			}
		case '"':
			inWord = true

			for index++; index < len(runes) && runes[index] != '"'; index++ {
				switch {
				case runes[index] == '\\' && index+1 < len(runes) &&
					strings.ContainsRune("\\\"$`", runes[index+1]):
					index++
				case runes[index] == '$' || runes[index] == '`':
					current.unclear = true
				}

				word.WriteRune(runes[index])
			}
		case '<', '>':
			// A redirection is not a word of the command: the number
			// before it, the operator and the file or descriptor after
			// it are left out.
			if inWord && strings.Trim(word.String(), "0123456789") == "" {
				word.Reset()

				inWord = false
			}

			endWord()

			current.unclear = true

			for index+1 < len(runes) && strings.ContainsRune("<>&| \t", runes[index+1]) {
				index++
			}

			for index+1 < len(runes) && !strings.ContainsRune(" \t\n;&|<>", runes[index+1]) {
				index++
			}
		case '$', '`', '(', ')', '{', '}', '*', '?', '[', '~', '#', '!':
			current.unclear = true
			inWord = true

			word.WriteRune(char)
		default:
			inWord = true

			word.WriteRune(char)
		}
	}

	endCommand()

	return commands
}

// environmentName tells whether name can be that of an environment
// variable.
func environmentName(name string) bool {
	if name == "" {
		return false
	}

	for index, char := range name {
		letter := char == '_' || char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z'

		if !letter && (index == 0 || char < '0' || char > '9') {
			return false
		}
	}

	return true
}
