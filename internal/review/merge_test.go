package review_test

import (
	"testing"

	"github.com/ek-hystax/porthole/internal/review"
)

func TestAConflictGoesBeforeTheStatus(t *testing.T) {
	t.Parallel()
	for want, merge := range map[review.MergeState]review.Merge{
		"clean":    {Status: "clean"},
		"dirty":    {Status: "dirty"},
		"conflict": {Status: "unknown", Conflict: true},
	} {
		if got := merge.State(); got != want {
			t.Errorf("the state of %+v is %q, want %q", merge, got, want)
		}
	}
}
