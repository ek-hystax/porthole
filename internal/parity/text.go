package parity

import (
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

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

// The two titles with the space around them, up to the next title or the end of the
// line. A watched login could be a title too, but not both of them side by side.
var jiraTitles = regexp.MustCompile(`(  JIRA *  JIRA STATUS *?)(?:  [^ ]|$)`)

// JiraColumns says which characters of each line the two Jira columns of a table take,
// with the gap before them: from start up to end. It is not ok when the table does
// not have both of them side by side.
func JiraColumns(table string) (start, end int, ok bool) {
	header, _, _ := strings.Cut(table, "\n")
	found := jiraTitles.FindStringSubmatchIndex(header)
	if found == nil {
		return 0, 0, false
	}
	return utf8.RuneCountInString(header[:found[2]]), utf8.RuneCountInString(header[:found[3]]), true
}

// WithoutJiraColumns takes the two columns out of the old table, if the new one does
// not have them. It leaves a table alone that does not have the form of one of
// gh-pr-tools, in which every line is as long as the header, counted in characters.
func WithoutJiraColumns(oldText, newText string) (text string, where []string) {
	start, end, ok := JiraColumns(oldText)
	if _, _, inNew := JiraColumns(newText); !ok || inNew {
		return oldText, nil
	}
	lines := strings.Split(oldText, "\n")
	length := utf8.RuneCountInString(lines[0])
	for i, line := range lines {
		characters := []rune(line)
		if line == "" && i == len(lines)-1 {
			continue // after the last line break
		}
		gapBefore, gapAfter := false, end == length
		if len(characters) == length {
			gapBefore = string(characters[start:start+2]) == "  "
			gapAfter = gapAfter || string(characters[end:end+2]) == "  "
		}
		if !gapBefore || !gapAfter {
			return oldText, nil
		}
		lines[i] = string(slices.Concat(characters[:start], characters[end:]))
	}
	return strings.Join(lines, "\n"), []string{"JIRA", "JIRA STATUS"}
}
