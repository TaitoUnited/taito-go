// Package shellargs reads a command of a POSIX shell, to tell where the
// arguments given to it go: where the command references them, such as
// "$@" or $1, or at its end, when what is added there can only become
// arguments of the last command.
//
// It is a scanner of the quoting and the structure of a command, not a
// parser of the whole language. A command that it cannot follow gets no
// arguments at its end, so that a mistake is a refusal and never an
// argument that runs as a command.
package shellargs

import (
	"regexp"
	"slices"
	"strings"
)

// Reference is what a command writes where the arguments belong.
const Reference = `"$@"`

// Placement tells how a command takes arguments.
type Placement struct {
	// References tells whether the command references the arguments
	// itself, outside single quotes, comments and the functions that it
	// defines, which have arguments of their own.
	References bool
	// Appended is the command with a reference to the arguments at its
	// end, or "" when that is not safe.
	Appended string
	// Reason tells why nothing can be added to the end, as the end of the
	// sentence "the command …".
	Reason string
}

// Read reads a command. It is meant to run with the arguments as its
// positional parameters, as in sh -c COMMAND NAME ARG.
func Read(command string) Placement {
	scan := &scanner{text: command}
	end := scan.commands(false)
	placement := Placement{References: scan.references || scan.lost && referenced(command)}

	switch {
	case placement.References:
	case scan.reason(end) != "":
		placement.Reason = scan.reason(end)
	default:
		placement.Appended = command[:end.offset] + " " + Reference
	}

	return placement
}

// referenced looks for a reference in a command whose structure the
// scanner could not follow, by its quoting alone.
func referenced(command string) bool {
	scan := &scanner{text: command}

	for scan.at < len(scan.text) && !scan.lost {
		scan.blanks()

		if scan.peek(0) == '#' {
			scan.comment()
		}

		if from := scan.at; !scan.word() || scan.at > from {
			continue
		}

		scan.skip(1)
	}

	return scan.references
}

// scanner reads the text from position at.
type scanner struct {
	text string
	at   int
	// references tells whether the arguments are referenced, functions
	// how many function bodies the scanner is in, and lost whether it
	// could not follow the text.
	references bool
	functions  int
	lost       bool
	// heredoc tells whether the text has a here-document, and pending are
	// those whose text starts at the next line.
	heredoc bool
	pending []heredoc
}

type heredoc struct {
	delimiter string
	// literal tells that the text expands nothing, and tabs that the
	// tabs before a line do not count.
	literal, tabs bool
}

// frame is a compound command that is open: "if", "do" for the loops,
// "case", "{" or "(".
type frame struct {
	kind string
	// function tells whether it is the body of a function.
	function bool
	// patterns tells whether a case is at the pattern of a clause.
	patterns bool
}

// tail is what the text read so far ends in.
type tail struct {
	// offset is where the last word ends.
	offset int
	// operator is the operator after the last word, or "".
	operator string
	// comment tells whether a comment came last, and lines whether a
	// command is on more than one line.
	comment, lines bool
	// closed is the word that ended a compound command, such as fi, when
	// only a redirection may follow it.
	closed string
	// name is the first word of the last simple command, words its number
	// of words, and other tells what it has besides words.
	name  string
	words int
	other string
}

// closers are the words that end a compound command, by what they end.
var closers = map[string]string{"fi": "if", "done": "do", "esac": "case", "}": "{"}

var assignment = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(?:\[[^]]*\])?\+?=`)

// reason tells why arguments cannot follow what the text ends in, or "".
func (scan *scanner) reason(end tail) string {
	switch {
	case scan.lost:
		return "has quotes, brackets or a compound command that Taito cannot follow"
	case scan.heredoc:
		return "has a here-document"
	case end.lines:
		return "has several lines"
	case end.comment:
		return "ends in a comment"
	case end.operator != "":
		return "ends in '" + end.operator + "'"
	case end.closed != "":
		return "ends in '" + end.closed + "'"
	case end.words == 0 && end.other != "":
		return "ends in " + end.other
	case end.words == 0:
		return "has no command at its end"
	case end.name == "[":
		return "ends in ']'"
	case end.name == "eval":
		return "ends in eval, which would run the arguments as shell commands"
	}

	return ""
}

// commands reads commands up to the end of the text or, when nested, up
// to the bracket that closes the substitution that they are in.
//
//nolint:gocognit,gocyclo,cyclop,funlen // One state machine reads better in one place.
func (scan *scanner) commands(nested bool) tail {
	var (
		stack []frame
		last  tail
		// start tells whether a command may start here, and function
		// whether the next compound command is the body of a function.
		start    = true
		function bool
		// newline tells that a line ended after a complete command.
		newline bool
		// target is the redirection whose target is the next word.
		target string
		// loop counts the words after for, up to the one after its name,
		// and subject those after case, up to in.
		loop, subject int
	)

	top := func() *frame {
		if len(stack) == 0 {
			return &frame{}
		}

		return &stack[len(stack)-1]
	}

	// begin starts a new simple command after an operator.
	begin := func(operator string) {
		start = true
		last.operator, last.closed = operator, ""
		last.name, last.words, last.other = "", 0, ""
	}

	// token notes that something other than a comment is read.
	token := func() {
		last.comment = false

		if newline {
			last.lines = true
		}
	}

	open := func(kind string) {
		stack = append(stack, frame{kind: kind, function: function})

		if function {
			scan.functions++
		}

		function = false

		begin("")
	}

	shut := func(kind, word string) {
		if top().kind != kind {
			scan.lost = true

			return
		}

		if top().function {
			scan.functions--
		}

		stack = stack[:len(stack)-1]

		begin("")

		start, last.closed = false, word
	}

	for !scan.lost {
		scan.blanks()

		// The arguments go after the last word, before a line break.
		switch c := scan.peek(0); {
		case scan.at >= len(scan.text):
			if nested || len(stack) > 0 || target != "" || function || subject > 0 {
				scan.lost = true
			}

			return last
		case c == '\n':
			scan.at++
			scan.heredocs()

			complete := last.words > 0 || last.closed != "" || last.other != ""

			// The line goes on after an operator such as && or |.
			if complete || last.operator == ";" || last.operator == "&" {
				newline = true
			}

			// What the text ends in stays when nothing follows.
			if complete && !scan.rest() {
				begin("")
			}
		case c == '#':
			scan.comment()

			last.comment = true
		case c == ';' || c == '&' || c == '|':
			token()

			operator := scan.operator()

			if loop == 1 {
				scan.reference()
			}

			loop = 0

			if strings.HasPrefix(operator, ";") && len(operator) > 1 {
				if top().kind != "case" {
					scan.lost = true
				}

				top().patterns = true
			}

			begin(operator)
		case c == '(':
			token()

			scan.at++

			switch {
			case top().patterns:
				// The bracket before a pattern is optional.
			case start:
				open("(")
			case last.words == 1 && scan.empty():
				function = true

				begin("")
			default:
				scan.lost = true
			}
		case c == ')':
			token()

			scan.at++

			switch {
			case top().patterns:
				top().patterns = false

				begin("")
			case top().kind == "(":
				shut("(", ")")

				last.offset = scan.at
			case nested && len(stack) == 0:
				return last
			default:
				scan.lost = true
			}
		case (c == '<' || c == '>') && scan.peek(1) != '(':
			token()

			target = scan.redirection()
			start = false

			if last.words == 0 && last.closed == "" {
				last.other = "a redirection"
			}

			last.operator = ""
		default:
			token()

			from := scan.at
			plain := scan.word()
			word := scan.text[from:scan.at]
			last.offset = scan.at

			switch {
			case target != "":
				if strings.HasPrefix(target, "<<") && target != "<<<" {
					scan.heredoc = true
					scan.pending = append(scan.pending, heredoc{
						delimiter: unquoted(word), literal: !plain, tabs: target == "<<-",
					})
				}

				target = ""

				continue
			// The number of a file descriptor, as in 2>&1.
			case plain && strings.Trim(word, "0123456789") == "" &&
				(scan.peek(0) == '<' || scan.peek(0) == '>'):
				continue
			case subject > 0:
				if subject++; subject > 2 {
					if subject, top().patterns = 0, true; word != "in" {
						scan.lost = true
					}
				}

				continue
			case top().patterns:
				if word == "esac" {
					shut("case", word)
				}

				continue
			case loop == 1:
				// for NAME without in goes through the arguments.
				if loop = 0; word != "in" {
					scan.reference()

					if word == "do" {
						begin("")

						continue
					}
				}
			}

			last.operator = ""

			if plain && (start || last.closed != "") {
				reserved := true

				switch word {
				case "if", "{":
					open(word)
				case "while", "until":
					open("do")
				case "for", "select":
					open("do")

					start, last.words, last.name, loop = false, 1, word, 2
				case "case":
					open("case")

					subject = 1
				case "then", "elif", "else", "do", "!":
					begin("")
				case "fi", "done", "esac", "}":
					shut(closers[word], word)
				case "function":
					function, start = true, true

					scan.blanks()
					scan.word()
					scan.blanks()

					if scan.peek(0) == '(' {
						scan.at++
						scan.lost = scan.lost || !scan.empty()
					}
				case "[[":
					scan.condition()
					begin("")

					start, last.closed, last.offset = false, "]]", scan.at
				default:
					reserved = false
				}

				if reserved {
					continue
				}
			}

			switch {
			case last.closed != "", function:
				scan.lost = true
			case last.words == 0 && assignment.MatchString(word):
				start, last.other = false, "an assignment"
			default:
				if last.words == 0 {
					last.name = unquoted(word)

					// getopts reads the arguments without naming them.
					if last.name == "getopts" {
						scan.reference()
					}
				}

				start = false
				last.words++

				if loop == 2 {
					loop = 1
				}
			}
		}
	}

	return last
}

// peek returns the byte at offset from the position, or 0 after the end.
func (scan *scanner) peek(offset int) byte {
	if scan.at+offset >= len(scan.text) {
		return 0
	}

	return scan.text[scan.at+offset]
}

// reference notes a reference to the arguments. In the body of a function
// it is one to the arguments of the function.
func (scan *scanner) reference() {
	if scan.functions == 0 {
		scan.references = true
	}
}

// skip moves on by count bytes, at most to the end.
func (scan *scanner) skip(count int) { scan.at = min(scan.at+count, len(scan.text)) }

// comment skips a comment, up to the end of its line.
func (scan *scanner) comment() {
	for scan.at < len(scan.text) && scan.peek(0) != '\n' {
		scan.at++
	}
}

// blanks skips spaces, tabs and the line breaks that a backslash hides.
func (scan *scanner) blanks() {
	for {
		switch c := scan.peek(0); {
		case c == ' ' || c == '\t':
			scan.at++
		case c == '\\' && scan.peek(1) == '\n':
			scan.skip(2)
		default:
			return
		}
	}
}

// rest tells whether only blanks, line breaks and comments follow.
func (scan *scanner) rest() bool {
	for _, line := range strings.Split(scan.text[scan.at:], "\n") {
		if line = strings.TrimSpace(line); line != "" && line[0] != '#' {
			return false
		}
	}

	return true
}

// empty reads the closing bracket of the () of a function.
func (scan *scanner) empty() bool {
	scan.blanks()

	if scan.peek(0) != ')' {
		return false
	}

	scan.at++

	return true
}

// operator reads an operator that ends a command.
func (scan *scanner) operator() string {
	for _, operator := range []string{";;&", ";;", ";&", "&&", "||", "|&"} {
		if strings.HasPrefix(scan.text[scan.at:], operator) {
			scan.at += len(operator)

			return operator
		}
	}

	scan.at++

	return scan.text[scan.at-1 : scan.at]
}

// redirection reads the operator of a redirection.
func (scan *scanner) redirection() string {
	for _, operator := range []string{"<<<", "<<-", "<<", "<&", "<>", ">>", ">&", ">|"} {
		if strings.HasPrefix(scan.text[scan.at:], operator) {
			scan.at += len(operator)

			return operator
		}
	}

	scan.at++

	return scan.text[scan.at-1 : scan.at]
}

// condition reads up to the end of a [[ condition of bash, where < and &&
// are no operators of the shell.
func (scan *scanner) condition() {
	for !scan.lost {
		scan.blanks()

		if scan.at >= len(scan.text) {
			scan.lost = true

			return
		}

		from := scan.at
		scan.word()

		if scan.text[from:scan.at] == "]]" {
			return
		}

		if scan.at == from {
			scan.at++
		}
	}
}

// word reads a word, and tells whether it has no quotes and expansions.
func (scan *scanner) word() (plain bool) {
	plain = true

	for scan.at < len(scan.text) && !scan.lost {
		switch c := scan.peek(0); c {
		case ' ', '\t', '\n', ';', '&', '|', '(', ')':
			return plain
		case '<', '>':
			// <(COMMAND) and >(COMMAND) of bash are words.
			if scan.peek(1) != '(' {
				return plain
			}

			scan.skip(2)
			scan.commands(true)

			plain = false
		case '\'':
			scan.until("'")

			plain = false
		case '"':
			scan.at++
			scan.quoted('"')

			plain = false
		case '\\':
			if scan.at+1 >= len(scan.text) {
				scan.lost = true
			}

			scan.skip(2)

			plain = false
		case '$':
			scan.dollar(false)

			plain = false
		case '`':
			scan.backquoted(false)

			plain = false
		default:
			scan.at++
		}
	}

	return plain
}

// until skips what is between the quote at the position and the next one.
func (scan *scanner) until(quote string) {
	length := strings.Index(scan.text[scan.at+1:], quote)

	if length < 0 {
		scan.lost = true

		return
	}

	scan.at += length + 2
}

// quoted reads text in which only $, ` and \ are special, up to end, or
// up to the end of the text when end is 0.
func (scan *scanner) quoted(end byte) {
	for scan.at < len(scan.text) && !scan.lost {
		switch c := scan.peek(0); {
		case end != 0 && c == end:
			scan.at++

			return
		case c == '\\':
			scan.skip(2)
		case c == '$':
			scan.dollar(true)
		case c == '`':
			scan.backquoted(true)
		default:
			scan.at++
		}
	}

	if end != 0 {
		scan.lost = true
	}
}

// dollar reads an expansion, or a dollar sign that is none.
func (scan *scanner) dollar(quoted bool) {
	switch c := scan.peek(1); {
	case c == '@' || c == '*' || c >= '1' && c <= '9':
		scan.reference()

		scan.skip(2)
	case c == '$' || c == '#' || c == '?' || c == '!' || c == '-' || c == '0':
		scan.skip(2)
	case c == '\'' && !quoted:
		// $'…' of bash, where a backslash hides a quote.
		scan.skip(2)

		for scan.at < len(scan.text) && scan.peek(0) != '\'' {
			if scan.peek(0) == '\\' {
				scan.skip(1)
			}

			scan.skip(1)
		}

		scan.lost = scan.lost || scan.at >= len(scan.text)
		scan.skip(1)
	case c == '{':
		scan.skip(2)
		scan.parameter(quoted)
	case c == '(' && scan.peek(2) == '(' && scan.arithmetic():
	case c == '(':
		scan.skip(2)
		scan.commands(true)
	default:
		scan.at++
	}
}

var (
	// argumentParameter is a parameter that is one or all of the
	// arguments, after ${ with # for its length or ! for what it names.
	argumentParameter = regexp.MustCompile(`^(?:[#!]?(?:[@*]|0*[1-9][0-9]*)|!#)`)
	parameterName     = regexp.MustCompile(`^[#!]?(?:[A-Za-z_][A-Za-z0-9_]*|[0-9]+|[@*#?$!-])?`)
)

// parameter reads an expansion after its ${.
func (scan *scanner) parameter(quoted bool) {
	rest := scan.text[scan.at:]

	if argumentParameter.MatchString(rest) {
		scan.reference()
	}

	scan.at += len(parameterName.FindString(rest))

	// In double quotes a single quote is one only in a pattern.
	quotes := !quoted || strings.ContainsRune("#%/", rune(scan.peek(0)))

	for scan.at < len(scan.text) && !scan.lost {
		switch c := scan.peek(0); {
		case c == '}':
			scan.at++

			return
		case c == '\\':
			scan.skip(2)
		case c == '\'' && quotes:
			scan.until("'")
		case c == '"':
			scan.at++
			scan.quoted('"')
		case c == '$':
			scan.dollar(quoted)
		case c == '`':
			scan.backquoted(quoted)
		default:
			scan.at++
		}
	}

	scan.lost = true
}

// arithmetic reads $((…)), and tells whether it is one: $( ( … ) ) can be
// written without the spaces.
func (scan *scanner) arithmetic() bool {
	before := *scan
	scan.skip(3)

	for depth := 0; scan.at < len(scan.text) && !scan.lost; {
		switch c := scan.peek(0); {
		case c == '(':
			depth++
			scan.at++
		case c == ')' && depth > 0:
			depth--
			scan.at++
		case c == ')' && scan.peek(1) == ')':
			scan.skip(2)

			return true
		case c == ')':
			*scan = before

			return false
		case c == '\\':
			scan.skip(2)
		case c == '$':
			scan.dollar(true)
		case c == '`':
			scan.backquoted(true)
		default:
			scan.at++
		}
	}

	*scan = before

	return false
}

// backquoted reads a command in backquotes, where a backslash hides $, `
// and itself from the shell outside, but not from the one that runs it.
func (scan *scanner) backquoted(quoted bool) {
	var inner strings.Builder

	for scan.at++; scan.at < len(scan.text); scan.at++ {
		c := scan.peek(0)

		if c == '`' {
			scan.at++

			nested := &scanner{text: inner.String(), functions: scan.functions}
			nested.commands(false)
			scan.references = scan.references || nested.references
			scan.lost = scan.lost || nested.lost

			return
		}

		if next := scan.peek(1); c == '\\' &&
			(next == '$' || next == '`' || next == '\\' || quoted && next == '"') {
			scan.at++
			c = next
		}

		inner.WriteByte(c)
	}

	scan.lost = true
}

// heredocs reads the text of the here-documents that start at this line.
func (scan *scanner) heredocs() {
	for _, document := range scan.pending {
		var body strings.Builder

		for scan.at < len(scan.text) {
			line, _, more := strings.Cut(scan.text[scan.at:], "\n")
			scan.at += len(line)

			if more {
				scan.at++
			}

			if document.tabs {
				line = strings.TrimLeft(line, "\t")
			}

			if line == document.delimiter {
				break
			}

			body.WriteString(line + "\n")
		}

		if !document.literal {
			nested := &scanner{text: body.String(), functions: scan.functions}
			nested.quoted(0)
			scan.references = scan.references || nested.references
			scan.lost = scan.lost || nested.lost
		}
	}

	scan.pending = nil
}

// unquoted removes the quotes of a word without expansions.
func unquoted(word string) string {
	return strings.Map(func(r rune) rune {
		if slices.Contains([]rune{'\'', '"', '\\'}, r) {
			return -1
		}

		return r
	}, word)
}
