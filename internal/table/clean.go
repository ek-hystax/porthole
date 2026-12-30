package table

import (
	"regexp"
	"strings"
	"unicode"
)

// escapeCode matches what a terminal takes for one command. The first alternative is
// for colours and moves, the second for links and window titles, which hold a text
// that ends with a code of its own, and the third for the rest.
var escapeCode = regexp.MustCompile(`(?:\x1b\[|\x{9b})[0-?]*[ -/]*[@-~]|(?:\x1b[\]PX^_]|[\x{90}\x{98}\x{9d}-\x{9f}])[^\x07\x1b\x{9c}]*(?:\x07|\x1b\\|\x{9c})|\x1b[ -/]*[0-~]`)

// Clean returns the text without escape codes and other control characters, and with
// a space in place of a tab or a line break. It also takes out the characters that
// force a direction on the text after them, because they mix up the columns.
func Clean(text string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= '\t' && r <= '\r', r == '\u0085', r == '\u2028', r == '\u2029':
			return ' '
		case unicode.IsControl(r), r >= '\u202a' && r <= '\u202e', r >= '\u2066' && r <= '\u2069':
			return -1
		}
		return r
	}, escapeCode.ReplaceAllString(text, ""))
}
