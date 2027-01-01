package review_test

import (
	"testing"

	"github.com/ek-hystax/porthole/internal/review"
)

func TestSettled(t *testing.T) {
	t.Parallel()
	for state, want := range map[review.PRState]bool{"": false, review.PROpen: false, review.PRMerged: true, review.PRClosed: true} {
		if got := (review.PR{State: state}).Settled(); got != want {
			t.Errorf("Settled() of a PR that is %q = %v, want %v", state, got, want)
		}
	}
}

func TestNamesTicket(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		pr   review.PR
		want bool
	}{
		"in the title":              {review.PR{Title: "PROJ-34: Limits"}, true},
		"at the end of the title":   {review.PR{Title: "Limits (PROJ-34)"}, true},
		"in lower case":             {review.PR{Title: "limits for proj-34"}, true},
		"in the branch":             {review.PR{Title: "Fix 34 of PROJ", Branch: "fix/proj-34_limits"}, true},
		"apart in the title":        {review.PR{Title: "Fix 34 of PROJ"}, false},
		"a longer number":           {review.PR{Title: "PROJ-345: Limits"}, false},
		"another project":           {review.PR{Title: "MYPROJ-34: Limits"}, false},
		"split over the two fields": {review.PR{Title: "-34", Branch: "PROJ"}, false},
	} {
		if got := tt.pr.NamesTicket("PROJ-34"); got != tt.want {
			t.Errorf("%s: NamesTicket() = %v, want %v", name, got, tt.want)
		}
	}
}
