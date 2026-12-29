package review

import (
	"maps"
	"slices"
)

// Approval is what the reviews of a PR add up to. The lists hold logins in
// alphabetical order, capitals first.
type Approval struct {
	Threshold int // how many approvals are needed
	Approvers []string
	// StaleApprovers approved an older commit than the newest one.
	StaleApprovers     []string
	ChangesRequestedBy []string
	Verdict            Verdict
}

// Verdict says whether a PR has the approvals it needs.
type Verdict string

// The verdicts.
const (
	VerdictApproved      Verdict = "approved"
	VerdictApprovedStale Verdict = "approved_stale" // only together with the stale approvals
	VerdictAwaiting      Verdict = "awaiting"
)

// Approval applies the approval rules. Of each reviewer only the latest review
// counts, whatever it says, so a comment after an approval cancels it. Someone
// who requests changes keeps the PR from being approved.
func (pr PR) Approval(threshold int) Approval {
	a := Approval{Threshold: threshold}
	for _, r := range pr.latestReviews() {
		switch {
		case r.State == ChangesRequested:
			a.ChangesRequestedBy = append(a.ChangesRequestedBy, r.Author)
		case r.State == Approved && r.Commit == pr.Head:
			a.Approvers = append(a.Approvers, r.Author)
		case r.State == Approved:
			a.StaleApprovers = append(a.StaleApprovers, r.Author)
		}
	}
	fresh, stale := len(a.Approvers), len(a.StaleApprovers)
	switch {
	case len(a.ChangesRequestedBy) > 0:
		a.Verdict = VerdictAwaiting
	case fresh >= threshold:
		a.Verdict = VerdictApproved
	case fresh+stale >= threshold:
		a.Verdict = VerdictApprovedStale
	default:
		a.Verdict = VerdictAwaiting
	}
	return a
}

// latestReviews returns the latest submitted review of each reviewer, by login.
// Reviews of the PR's author do not count. An app and a person can have the same
// login, so nobody counts as the author of a PR by an app. All deleted accounts
// together are one reviewer, because nothing tells them apart, not even from a
// deleted author.
func (pr PR) latestReviews() []Review {
	latest := map[string]Review{}
	for _, r := range pr.Reviews {
		byAuthor := r.Author == pr.Author && pr.Author != "" && !pr.ByApp
		if r.State == Pending || byAuthor {
			continue
		}
		// Of two at the same time, the later one in the list counts.
		if last, ok := latest[r.Author]; !ok || !r.SubmittedAt.Before(last.SubmittedAt) {
			latest[r.Author] = r
		}
	}
	reviews := make([]Review, 0, len(latest))
	for _, login := range slices.Sorted(maps.Keys(latest)) {
		reviews = append(reviews, latest[login])
	}
	return reviews
}
