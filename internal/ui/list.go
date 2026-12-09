package ui

import (
	"charm.land/lipgloss/v2/list"
	"charm.land/lipgloss/v2/tree"
)

// Bullets returns items as a bullet list.
func Bullets(items ...string) Block { return listOf(list.Bullet, items) }

// Numbered returns items as a numbered list.
func Numbered(items ...string) Block { return listOf(list.Arabic, items) }

func listOf(enumerator list.Enumerator, items []string) Block {
	values := make([]any, len(items))

	for index, item := range items {
		values[index] = item
	}

	rendered := list.New(values...).
		Enumerator(enumerator).
		EnumeratorStyle(styles[Muted].PaddingRight(1)).
		ItemStyle(base)

	return Text(rendered.String())
}

// Tree is a label with the trees below it, drawn with branch lines.
type Tree struct {
	Label    string
	Children []Tree
}

func (root Tree) Render(bool) string {
	rendered := root.node().
		Enumerator(tree.RoundedEnumerator).
		EnumeratorStyle(styles[Muted].PaddingRight(1)).
		IndenterStyle(styles[Muted].PaddingRight(1)).
		ItemStyle(base)

	return rendered.String() + "\n"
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
