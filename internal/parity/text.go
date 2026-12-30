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
// links. Everything else counts, spaces too. The report names each allowed difference
// that it skipped.
func CompareText(oldText, newText string, allowed ...Allowance) Result {
	oldText, newText = colourOrLink.ReplaceAllString(oldText, ""), colourOrLink.ReplaceAllString(newText, "")
	var result Result
	for _, a := range allowed {
		text, where := a.SkipText(oldText, newText)
		if len(where) > 0 {
			oldText = text
			result.skipped = append(result.skipped, a.report(where))
		}
	}
	result.diff = cmp.Diff(strings.Split(oldText, "\n"), strings.Split(newText, "\n"))
	return result
}
