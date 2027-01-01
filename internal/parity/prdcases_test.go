package parity_test

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/ek-hystax/porthole/internal/parity"
)

// One PR of each kind is compared. A kind has what changes the lines of prd and is in the
// document, and who is asked for a review is not in it.
func TestPrdCasesHaveOneOfEachKind(t *testing.T) {
	t.Parallel()
	// more goes into the approval.
	pr := func(number, title, branch, decision, more, reviews, requested string) string {
		return `{"number": ` + number + `, "title": "` + title + `", "branch": "` + branch + `", "approval": {"decision": "` + decision + `"` + more + `}, "reviews": [` + reviews + `], "requestedFromMe": ` + requested + `}`
	}
	const stale, changes = `, "staleApprovers": ["ann"]`, `, "changesRequestedBy": ["ann"]`
	cases, err := parity.PrdCases(document(
		pr("1", "One", "limits", "awaiting", "", "", "true"),
		pr("2", "Two", "limits", "awaiting", "", "", "true"),
		pr("3", "Three", "limits", "awaiting", "", "{}", "true"),
		pr("4", "Four", "limits", "approved_stale", stale, "{}", "true"),
		pr("5", "Five", "limits", "awaiting", stale, "{}", "true"),
		pr("6", "Six", "limits", "approved", "", "{}", "false"),
		pr("7", "Seven", "limits", "approved", "", "{}, {}", "false"),
		pr("8", "Eight", "limits", "awaiting", changes, "{}", "true"),
		pr("9", "PROJ-9: Nine", "limits", "approved", "", "{}", "false"),
		pr("10", "Ten", "bug/proj-10", "approved", "", "{}", "false"),
		pr("11", "Eleven", "proj-11", "awaiting", "", "{}", "true"),
	))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range cases {
		got = append(got, c.String())
		if !c.Text {
			t.Errorf("%s is not compared as text", c)
		}
	}
	// By a branch or a ticket, the old tool fails when another open PR has it too.
	if diff := cmp.Diff([]string{"prd 1", "prd 3", "prd 4", "prd 5", "prd 6", "prd 8", "prd 9", "prd 11"}, got); diff != "" {
		t.Errorf("cases (-want +got):\n%s", diff)
	}
}

// No PR means that nothing is compared, which must not look like a success.
func TestPrdCasesNeedAPR(t *testing.T) {
	t.Parallel()
	for _, text := range []string{document(), "no JSON"} {
		if cases, err := parity.PrdCases(text); err == nil {
			t.Errorf("%q: got %v and no error", text, cases)
		}
	}
}
