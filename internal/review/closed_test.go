package review_test

import (
	"slices"
	"testing"
	"time"

	"github.com/ek-hystax/porthole/internal/review"
)

func TestStaleBranches(t *testing.T) {
	t.Parallel()
	day := func(n int) time.Time { return time.Date(2026, 12, n, 9, 0, 0, 0, time.UTC) }
	pr := func(number int, closedAt time.Time, exists bool) review.ClosedPR {
		return review.ClosedPR{Number: number, ClosedAt: closedAt, BranchExists: exists}
	}
	tests := map[string]struct {
		prs  []review.ClosedPR
		want []int
	}{
		"no PRs":                        {nil, nil},
		"a deleted branch":              {[]review.ClosedPR{pr(1, day(1), false), pr(2, day(2), true)}, []int{2}},
		"the first one closed is first": {[]review.ClosedPR{pr(1, day(3), true), pr(2, day(1), true), pr(3, day(2), true)}, []int{2, 3, 1}},
		"closed at the same time":       {[]review.ClosedPR{pr(3, day(2), true), pr(1, day(2), true), pr(2, day(2), true), pr(4, day(1), true)}, []int{4, 3, 1, 2}},
		"opened again":                  {[]review.ClosedPR{pr(1, day(1), true), pr(2, time.Time{}, true)}, []int{1}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var got []int
			for _, pr := range review.StaleBranches(tt.prs) {
				got = append(got, pr.Number)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}
