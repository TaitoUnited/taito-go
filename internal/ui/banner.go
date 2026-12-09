package ui

import "strings"

// Banner is a word in large letters made of blocks, for the places where
// the program introduces itself. It shows only in a terminal with UTF-8;
// elsewhere Plain is printed in its place, or nothing if Plain is empty.
type Banner struct {
	// Word is drawn in large letters. Letters without a glyph are left
	// out; a space separates words.
	Word string
	// Plain is the line for output that is not a terminal.
	Plain string
}

// glyphRows is the height of a glyph in pixels.
const glyphRows = 5

// pixel is one pixel of a glyph: two cells, which make a square.
const pixel = "██"

// glyphs are the letters of a banner, five rows each, with # for a pixel.
var glyphs = map[rune][glyphRows]string{
	'a': {" # ", "# #", "###", "# #", "# #"},
	'c': {"###", "#  ", "#  ", "#  ", "###"},
	'g': {"###", "#  ", "# #", "# #", "###"},
	'i': {"#", "#", "#", "#", "#"},
	'l': {"#  ", "#  ", "#  ", "#  ", "###"},
	'o': {"###", "# #", "# #", "# #", "###"},
	't': {"###", " # ", " # ", " # ", " # "},
	' ': {" ", " ", " ", " ", " "},
}

func (banner Banner) Render(terminal bool) string {
	if !terminal || !utf8Locale(getenv) {
		if banner.Plain == "" {
			return ""
		}

		return banner.Plain + "\n"
	}

	var text strings.Builder

	for row := range glyphRows {
		var line strings.Builder

		for _, letter := range strings.ToLower(banner.Word) {
			glyph, known := glyphs[letter]

			if !known {
				continue
			}

			for _, dot := range glyph[row] + " " {
				if dot == '#' {
					line.WriteString(pixel)
				} else {
					line.WriteString(strings.Repeat(" ", len([]rune(pixel))))
				}
			}
		}

		text.WriteString(Brand.Render(strings.TrimRight(line.String(), " ")) + "\n")
	}

	return text.String()
}
