package parity

import (
	"regexp"
	"strings"

	"github.com/google/go-cmp/cmp"
)

// The codes for colours and other styles, and the ones around a link (OSC 8).
// The second hold the address, so a wrong address is not found.
var colourOrLink = regexp.MustCompile(`\x1b\[[0-9;:]*m|\x1b\]8;[^\x07\x1b]*(?:\x07|\x1b\\)`)

// CompareText compares output for a reader, without the codes for colours and
// links. Everything else counts, spaces too.
func CompareText(oldText, newText string) Result {
	lines := func(text string) []string {
		return strings.Split(colourOrLink.ReplaceAllString(text, ""), "\n")
	}
	return Result{diff: cmp.Diff(lines(oldText), lines(newText))}
}
