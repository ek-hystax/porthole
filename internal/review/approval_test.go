package review_test

import (
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/ek-hystax/porthole/internal/review"
)

const (
	head = "head-commit"
	old  = "older-commit"
)

// by returns a review of the head commit, submitted at an hour of one day.
func by(author string, state review.State, hour int) review.Review {
	return review.Review{Author: author, State: state, Commit: head, SubmittedAt: time.Date(2026, 12, 1, hour, 0, 0, 0, time.UTC)}
}

func onOldCommit(r review.Review) review.Review {
	r.Commit = old
	return r
}

// This looks like a bug and is a rule of gh-pr-tools: the latest review counts,
// also when it is only a comment.
func TestALaterCommentCancelsAnApproval(t *testing.T) {
	t.Parallel()
	pr := review.PR{Author: "author", Head: head, Reviews: []review.Review{by("ann", review.Approved, 9)}}
	if got := pr.Approval(1).Verdict; got != review.VerdictApproved {
		t.Fatalf("verdict = %q before the comment, want %q", got, review.VerdictApproved)
	}
	pr.Reviews = append(pr.Reviews, by("ann", review.Commented, 10))
	if got := pr.Approval(1); got.Verdict != review.VerdictAwaiting || len(got.Approvers) != 0 {
		t.Errorf("after the comment: %+v, want no approvers and %q", got, review.VerdictAwaiting)
	}
}

func TestStaleApprovals(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		reviews      []review.Review
		fresh, stale []string
	}{
		"an approval of the head commit is fresh": {
			[]review.Review{by("ann", review.Approved, 9)}, []string{"ann"}, nil,
		},
		"a push after the approval makes it stale": {
			[]review.Review{onOldCommit(by("ann", review.Approved, 9))}, nil, []string{"ann"},
		},
		"a second approval after the push is fresh again": {
			[]review.Review{onOldCommit(by("ann", review.Approved, 9)), by("ann", review.Approved, 10)}, []string{"ann"}, nil,
		},
		"a stale approval taken back by a comment is gone": {
			[]review.Review{onOldCommit(by("ann", review.Approved, 9)), by("ann", review.Commented, 10)}, nil, nil,
		},
		"each reviewer is judged alone": {
			[]review.Review{onOldCommit(by("ann", review.Approved, 9)), by("bob", review.Approved, 9)}, []string{"bob"}, []string{"ann"},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := review.PR{Author: "author", Head: head, Reviews: tt.reviews}.Approval(1)
			if diff := cmp.Diff(tt.fresh, got.Approvers, emptyIsNil); diff != "" {
				t.Errorf("approvers mismatch (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(tt.stale, got.StaleApprovers, emptyIsNil); diff != "" {
				t.Errorf("stale approvers mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

// Both logins are empty, and that does not make them the same person.
func TestADeletedReviewerIsNotTheDeletedAuthor(t *testing.T) {
	t.Parallel()
	pr := review.PR{Author: "", Head: head, Reviews: []review.Review{by("", review.Approved, 9)}}
	if got := pr.Approval(1).Verdict; got != review.VerdictApproved {
		t.Errorf("verdict = %q, want %q", got, review.VerdictApproved)
	}
}

func TestVerdictAgainstTheThreshold(t *testing.T) {
	t.Parallel()
	fresh, stale := by("ann", review.Approved, 9), onOldCommit(by("bob", review.Approved, 9))
	tests := map[string]struct {
		threshold int
		reviews   []review.Review
		want      review.Verdict
	}{
		"one of one":              {1, []review.Review{fresh}, review.VerdictApproved},
		"one of two":              {2, []review.Review{fresh}, review.VerdictAwaiting},
		"two of two":              {2, []review.Review{fresh, by("cid", review.Approved, 9)}, review.VerdictApproved},
		"stale ones fill the gap": {2, []review.Review{fresh, stale}, review.VerdictApprovedStale},
		"stale ones do not fill the gap": {
			3, []review.Review{fresh, stale}, review.VerdictAwaiting,
		},
		"enough fresh ones, so a stale one does not matter": {1, []review.Review{fresh, stale}, review.VerdictApproved},
		"requested changes beat any number of approvals": {
			1, []review.Review{fresh, by("cid", review.Approved, 9), by("dan", review.ChangesRequested, 9)}, review.VerdictAwaiting,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := review.PR{Author: "author", Head: head, Reviews: tt.reviews}.Approval(tt.threshold)
			if got.Verdict != tt.want || got.Threshold != tt.threshold {
				t.Errorf("got %q for a threshold of %d, want %q for %d", got.Verdict, got.Threshold, tt.want, tt.threshold)
			}
		})
	}
}
