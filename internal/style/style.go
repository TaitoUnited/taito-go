// Package style prints text in the output styles of taito, such as the
// title and note styles that the runtime exports as H1s, H1e, NOTEs and
// NOTEe.
package style

import (
	"os"
	"strconv"
	"strings"
)

// Styled returns the text between the start and end styles that the
// runtime exports, such as H1s and H1e, with their echo escapes.
func Styled(style, text string) string {
	return EchoEscapes(os.Getenv(style+"s")) + text + EchoEscapes(os.Getenv(style+"e"))
}

// EchoEscapes interprets the backslash escapes of Bash's echo -e.
func EchoEscapes(text string) string {
	var out strings.Builder

	for i := 0; i < len(text); i++ {
		if text[i] != '\\' || i+1 == len(text) {
			out.WriteByte(text[i])
			continue
		}

		i++

		switch text[i] {
		case 'a':
			out.WriteByte('\a')
		case 'b':
			out.WriteByte('\b')
		case 'e', 'E':
			out.WriteByte(0x1b)
		case 'f':
			out.WriteByte('\f')
		case 'n':
			out.WriteByte('\n')
		case 'r':
			out.WriteByte('\r')
		case 't':
			out.WriteByte('\t')
		case 'v':
			out.WriteByte('\v')
		case '\\':
			out.WriteByte('\\')
		case 'x':
			end := i + 1

			for end < len(text) && end < i+3 && strings.ContainsRune("0123456789abcdefABCDEF", rune(text[end])) {
				end++
			}

			if end == i+1 {
				out.WriteString(`\x`)
				continue
			}

			value, _ := strconv.ParseUint(text[i+1:end], 16, 8)
			out.WriteByte(byte(value))

			i = end - 1
		case '0':
			end := i + 1

			for end < len(text) && end < i+4 && text[end] >= '0' && text[end] <= '7' {
				end++
			}

			value, _ := strconv.ParseUint("0"+text[i+1:end], 8, 8)
			out.WriteByte(byte(value))

			i = end - 1
		default:
			out.WriteByte('\\')
			out.WriteByte(text[i])
		}
	}

	return out.String()
}
