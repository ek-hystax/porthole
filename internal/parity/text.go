package parity

import (
	"regexp"
	"slices"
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

// numberOrLink is what the PR column of a table holds.
var numberOrLink = regexp.MustCompile(`^(?:#|https://\S+/pull/)\d+$`)

// mergeStatesInTable reads the MERGE column, which is the last one of a table that has it.
// A title can also name a PR, but its column is before the one of the PR.
func mergeStatesInTable(text string) map[string]string {
	header, rows, _ := strings.Cut(colourOrLink.ReplaceAllString(text, ""), "\n")
	if !strings.HasSuffix(strings.TrimSpace(header), " MERGE") {
		return nil
	}
	states := map[string]string{}
	for row := range strings.Lines(rows) {
		words := strings.Fields(row)
		for _, word := range slices.Backward(words) {
			if numberOrLink.MatchString(word) {
				states[word] = words[len(words)-1]
				break
			}
		}
	}
	return states
}
