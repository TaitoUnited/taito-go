package ui

import (
	"strings"

	"charm.land/lipgloss/v2/list"
	"charm.land/lipgloss/v2/tree"
)

// Bullets returns items as a bullet list. An item wraps to the width of
// the output, below its first line.
func Bullets(items ...string) Block { return itemList{bullet, items} }

// bullet starts an item of a bullet list with Bullet, which falls back
// to ASCII.
func bullet(list.Items, int) string { return Bullet() }

// Numbered returns items as a numbered list. An item wraps to the width
// of the output, below its first line.
func Numbered(items ...string) Block { return itemList{list.Arabic, items} }

type itemList struct {
	enumerator list.Enumerator
	items      []string
}

func (items itemList) Render(terminal bool) string { return items.fit(terminal, MaxWidth) }

func (items itemList) fit(_ bool, width int) string {
	// The enumerators are padded to the widest of them and a space.
	indent := 0

	for index := range items.items {
		indent = max(indent, Width(items.enumerator(nil, index))+1)
	}

	values := make([]any, len(items.items))

	for index, item := range items.items {
		values[index] = strings.Join(wrap(item, max(width-indent, 1)), "\n")
	}

	rendered := list.New(values...).
		Enumerator(items.enumerator).
		EnumeratorStyle(styles[Muted].PaddingRight(1)).
		ItemStyle(base)

	// lipgloss pads the lines of an item to the same width.
	lines := strings.Split(rendered.String(), "\n")

	for index, line := range lines {
		lines[index] = strings.TrimRight(line, " ")
	}

	return strings.Join(lines, "\n") + "\n"
}

// Tree is a label with the trees below it, drawn with branch lines.
type Tree struct {
	Label    string
	Children []Tree
}

func (root Tree) Render(bool) string {
	rendered := root.node().
		Enumerator(branch).
		Indenter(indent).
		EnumeratorStyle(styles[Muted].PaddingRight(1)).
		IndenterStyle(styles[Muted].PaddingRight(1)).
		ItemStyle(base)

	// lipgloss pads the lines of an item to the same width.
	lines := strings.Split(rendered.String(), "\n")

	for index, line := range lines {
		lines[index] = strings.TrimRight(line, " ")
	}

	return strings.Join(lines, "\n") + "\n"
}

func (root Tree) node() *tree.Tree {
	node := tree.Root(root.Label)

	for _, child := range root.Children {
		if len(child.Children) == 0 {
			node.Child(child.Label)
		} else {
			node.Child(child.node())
		}
	}

	return node
}

// branch draws the line to a child of a tree, in ASCII where the locale
// is not UTF-8.
func branch(children tree.Children, index int) string {
	return branchLine(children.Length()-1 == index)
}

// branchLine is the branch line of an item that others follow, or of the
// last one.
func branchLine(last bool) string {
	if last {
		return symbol("╰──", "`--")
	}

	return symbol("├──", "|--")
}

// indent draws the line that passes the children of an earlier child.
func indent(children tree.Children, index int) string {
	if children.Length()-1 == index {
		return "   "
	}

	return symbol("│  ", "|  ")
}
