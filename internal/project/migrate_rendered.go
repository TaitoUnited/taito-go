package project

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// The kinds of rendered files, which the Bash version substituted in two
// ways: the helm plugin read $$ as a literal $ and ran envsubst on the
// rest, and the terraform plugin ran envsubst alone, for which $$ is
// nothing special.
const (
	renderedHelm      = "helm"
	renderedTerraform = "terraform"
)

// BareReferencesItem is the checklist item of the $NAME references of
// rendered files that the migration cannot write as ${NAME}.
const BareReferencesItem = "bare-references"

// bashSegment is a part of a line of a rendered file as the Bash version
// read it: literal text, or a reference to name, with or without braces.
type bashSegment struct {
	literal string
	name    string
	braced  bool
	raw     string
}

func nameStart(c byte) bool { return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }

func nameByte(c byte) bool { return nameStart(c) || c >= '0' && c <= '9' }

// bashSegments splits line as envsubst read it, which replaced $NAME and
// ${NAME}, after the $$ of a Helm file, a literal $. dollarName tells that
// a $$ of a Helm file comes before a name, as in $$name, which the Go
// version cannot write in a form that a second migration reads the same.
func bashSegments(line, kind string) (segments []bashSegment, dollarName bool) {
	var literal strings.Builder

	flush := func() {
		if literal.Len() > 0 {
			segments = append(segments, bashSegment{literal: literal.String()})
			literal.Reset()
		}
	}

	for index := 0; index < len(line); {
		rest := line[index:]

		switch {
		case kind == renderedHelm && strings.HasPrefix(rest, "$$"):
			literal.WriteByte('$')

			dollarName = dollarName || len(rest) > 2 && nameStart(rest[2])
			index += 2
		case strings.HasPrefix(rest, "${"):
			end := 2

			for end < len(rest) && nameByte(rest[end]) {
				end++
			}

			if end > 2 && nameStart(rest[2]) && end < len(rest) && rest[end] == '}' {
				flush()

				segments = append(
					segments,
					bashSegment{name: rest[2:end], braced: true, raw: rest[:end+1]},
				)
				index += end + 1

				continue
			}

			literal.WriteString("${")

			index += 2
		case rest[0] == '$' && len(rest) > 1 && nameStart(rest[1]):
			end := 2

			for end < len(rest) && nameByte(rest[end]) {
				end++
			}

			flush()

			segments = append(segments, bashSegment{name: rest[1:end], raw: rest[:end]})
			index += end
		default:
			literal.WriteByte(rest[0])

			index++
		}
	}

	flush()

	return segments, dollarName
}

// goRendered writes a line of a rendered file of the Bash version so that
// the Go version renders it alike: a reference to a name that known
// returns becomes ${NEW}, literal text escapes the ${ that the Go
// version would read as a reference as $${, and other references stay as
// they are. It returns the line, the names of the bare references that it
// left as text, and whether the line cannot be written safely: a literal
// $ right before a reference, which the Go version would read as $${,
// or the $$name of a Helm file.
func goRendered(
	line, kind string,
	known func(string) (string, bool),
) (written string, bare []string, unsafe bool) {
	segments, dollarName := bashSegments(line, kind)

	var out strings.Builder

	for _, segment := range segments {
		if segment.literal != "" {
			out.WriteString(escapeLiteral(segment.literal))
			continue
		}

		name, found := known(segment.name)

		switch {
		case (found || segment.braced) && strings.HasSuffix(out.String(), "$"):
			unsafe = true
		case found:
			out.WriteString("${" + name + "}")
			continue
		case !segment.braced:
			bare = append(bare, segment.name)
		}

		out.WriteString(segment.raw)
	}

	return out.String(), bare, unsafe || dollarName
}

// escapeLiteral writes text so that the Go version renders it as it is:
// a ${ that it would read as a reference, or as the $${ of a literal ${,
// gets one more $ before it.
func escapeLiteral(text string) string {
	var out strings.Builder

	for index := 0; index < len(text); index++ {
		if strings.HasPrefix(text[index:], "${") {
			end := index + 2

			for end < len(text) && nameByte(text[end]) {
				end++
			}

			reference := end > index+2 && nameStart(text[index+2]) && end < len(text) &&
				text[end] == '}'

			if reference || index > 0 && text[index-1] == '$' {
				out.WriteByte('$')
			}
		}

		out.WriteByte(text[index])
	}

	return out.String()
}

// renderedEdits writes the references of the rendered files as the Go
// version reads them: $NAME as ${NAME} and the $$ of a Helm file as $, for
// the names that the project sets, that the migration renames and that
// Taito provides. It replaces the edit that renamed the references of a
// line. The other bare references, and the lines that cannot be written
// safely, go on the checklist.
func (m *migrator) renderedEdits() {
	if m.usage == nil {
		return
	}

	known := func(name string) (string, bool) {
		if renamed, found := m.fileNames[name]; found {
			return renamed, true
		}

		return name, provided(name) || m.raw[name] || commandState[name] != ""
	}

	var (
		uses, unsafeUses []Use
		names, shell     []string
		rewritten        int
	)

	for _, file := range slices.Sorted(maps.Keys(m.rendered)) {
		scanned := m.usage.files[file]

		if scanned == nil {
			continue
		}

		for index, line := range scanned.lines {
			if scanned.comment[index] || !strings.Contains(line, "$") {
				continue
			}

			text := strings.TrimRight(line, "\r\n")
			written, bare, unsafe := goRendered(text, m.renderedKinds[file], known)
			use := Use{File: file, Line: index + 1, Text: strings.TrimSpace(text)}

			for _, name := range bare {
				list := &names

				if shellName.MatchString(name) {
					list = &shell
				}

				if !slices.Contains(*list, name) {
					*list = append(*list, name)
				}
			}

			if len(bare) > 0 {
				uses = append(uses, use)
			}

			if unsafe {
				unsafeUses = append(unsafeUses, use)
				continue
			}

			if m.setEdit(file, index+1, text, written) {
				rewritten++
			}
		}
	}

	if rewritten > 0 {
		lines := fmt.Sprintf("%d lines", rewritten)

		if rewritten == 1 {
			lines = "1 line"
		}

		m.noteWith(
			noteDetail{
				summary: lines + " of rendered files: $NAME as ${NAME}, and $$ of Helm files as $",
				guide:   guideVariables,
			},
			NoteMapped,
			"rendered files",
			lines+": $NAME as ${NAME}, as the Go version replaces only ${NAME}, and the $$ "+
				"of a Helm values file as $, which the helm plugin of the Bash version read as a literal $",
			"",
		)
	}

	m.bareReferencesItem(slices.Concat(uses, unsafeUses), names, shell, len(unsafeUses) > 0)
}

// setEdit makes the edit of a line of file give written, in place of the
// edit that planEdits made, and tells whether that changes what the
// line becomes.
func (m *migrator) setEdit(file string, line int, text, written string) bool {
	position := slices.IndexFunc(m.edits, func(edit FileEdit) bool {
		return edit.File == file && edit.Line == line
	})

	if position >= 0 {
		before := m.edits[position].New
		m.edits[position].New = written

		if written == text {
			m.edits = slices.Delete(m.edits, position, position+1)
		}

		return written != before
	}

	if written == text {
		return false
	}

	// After the edits of the file before the line, or before the first
	// edit of a later file.
	at := slices.IndexFunc(m.edits, func(edit FileEdit) bool {
		return cmp.Or(strings.Compare(edit.File, file), edit.Line-line) > 0
	})

	if at < 0 {
		at = len(m.edits)
	}

	m.edits = slices.Insert(m.edits, at, FileEdit{File: file, Line: line, Old: text, New: written})

	return true
}

// bareReferencesItem puts on the checklist the bare references of the
// rendered files that are no known name, and the lines that the migration
// cannot write safely.
func (m *migrator) bareReferencesItem(uses []Use, names, shell []string, unsafe bool) {
	if len(uses) == 0 {
		return
	}

	slices.SortFunc(uses, func(a, b Use) int {
		return cmp.Or(strings.Compare(a.File, b.File), a.Line-b.Line)
	})
	uses = slices.Compact(uses)

	slices.Sort(names)
	slices.Sort(shell)

	var parts []string

	if len(names) > 0 {
		parts = append(parts, "$"+strings.Join(names, ", $")+", which taito-config.sh does not set")
	}

	if len(shell) > 0 {
		parts = append(
			parts,
			"$"+strings.Join(shell, ", $")+", which look like variables of the shell "+
				"or the CI system",
		)
	}

	if unsafe {
		parts = append(
			parts,
			"a $ right before a reference, or a $$name of a Helm file, which the "+
				"migration cannot write in the form of the Go version",
		)
	}

	m.checklist.add(ChecklistItem{
		ID:    BareReferencesItem,
		Kind:  ItemDecide,
		Title: "Check the $ references of rendered files that the Go version passes on as text",
		Uses:  uses,
		Why: "the Bash version ran these files through envsubst, which replaced every $NAME, with " +
			"nothing when the name was not set or with the value of the shell or CI environment; the " +
			"Go version replaces only ${NAME} and passes the rest on to Helm or Terraform as it is, " +
			"without an error. The lines have " + strings.Join(
			parts,
			"; ",
		) + ". A value such as a " +
			"password hash ($2y$10$…) often only looks like a reference",
		Do: "Where the line means a variable, write ${NAME} and define NAME under variables in " +
			"taito.yaml. Where the text is meant as it is, leave it. Then mark this as done.",
		Guide: guideVariables,
	})
}
