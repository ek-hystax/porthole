package review

import (
	"slices"
	"time"
)

// ClosedPR is a PR that a search has found as merged or closed, with what is known about its
// branch. Somebody can have opened it again since.
type ClosedPR struct {
	Number       int
	Title        string
	URL          string
	Branch       string // its name, which stays known after the branch is deleted
	BranchExists bool
	Author       string    // a login, or empty when the account is deleted
	ClosedAt     time.Time // zero when the PR is open again
	Merged       bool
}

// IsOpenAgain says whether the PR is open. The search of a code host can lag behind.
func (pr ClosedPR) IsOpenAgain() bool { return pr.ClosedAt.IsZero() }

// StaleBranches returns the closed PRs whose branch still exists, the one closed longest ago
// first. PRs that were closed at the same time stay in their order. The branch of a PR that is
// open again is in use, so it is left out.
func StaleBranches(prs []ClosedPR) []ClosedPR {
	var stale []ClosedPR
	for _, pr := range prs {
		if pr.BranchExists && !pr.IsOpenAgain() {
			stale = append(stale, pr)
		}
	}
	slices.SortStableFunc(stale, func(a, b ClosedPR) int { return a.ClosedAt.Compare(b.ClosedAt) })
	return stale
}
