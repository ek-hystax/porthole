package cli

import (
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/ek-hystax/porthole/internal/review"
)

// GitHub can tell everything, so a command only shows this for the tickets. For another
// code host, a column of zeros would say something that nobody knows.
func TestAColumnThatNobodyCanFillIsHidden(t *testing.T) {
	t.Parallel()
	all := []string{"TITLE", "PR", "AUTHOR", "STATUS", "MINE", "APPROVALS", "THREADS", "VIEWED", "NEW CHANGES", "PENDING SINCE", "UPDATED", "CI", "JIRA", "JIRA STATUS", "AGE", "SIZE", "MERGE"}
	for hidden, lacks := range map[string][]capability{"": nil, "VIEWED": {viewedFiles}, "CI": {ciChecks}, "SIZE": {sizes}, "MERGE": {mergeStates}, "JIRA, JIRA STATUS": {tickets}} {
		var want []string
		for _, title := range all {
			if !slices.Contains(strings.Split(hidden, ", "), title) {
				want = append(want, title)
			}
		}
		got := newTodoTable(todoReport{lacks: lacks, prs: []review.PR{{Number: 7}}}, tableLook{long: true})
		if diff := cmp.Diff(want, got.Header); diff != "" {
			t.Errorf("titles without %q (-want +got):\n%s", hidden, diff)
		}
		if len(got.Rows) != 1 || len(got.Rows[0]) != len(want) {
			t.Errorf("without %q the row has another length than the header: %v", hidden, got.Rows)
		}
	}
}
