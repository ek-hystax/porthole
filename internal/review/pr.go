package review

import (
	"slices"
	"time"
)

// PR is a pull request and what is known about its review.
type PR struct {
	Number    int
	Title     string
	URL       string
	Branch    string
	Author    string // a login, or empty when the account is deleted
	ByApp     bool   // the author is an app and not a person
	Draft     bool
	CreatedAt time.Time
	UpdatedAt time.Time
	Head      string   // the ID of the newest commit
	Reviews   []Review // in the order the code host lists them
	// MoreReviews says that the code host has more reviews than are in Reviews.
	MoreReviews bool
	Requested   []Reviewer // whose review is asked for
	// Assignees are logins. They are empty when the command does not ask for them.
	Assignees []string
	Threads   *Threads // nil when they are not known
	Files     *Files   // nil when they are not known
	// Checks are nil when they are not known. A PR without checks has an empty list.
	Checks *Checks
	Size   *Size  // nil when it is not known
	Merge  *Merge // nil when it is not known
	// Ticket is nil when the PR names none, or when the command did not look for one.
	Ticket *Ticket
	// State and ClosedAt are empty when the command does not ask for them.
	State    PRState
	ClosedAt time.Time // also when it was merged, and zero while it is open
}

// Reviewer is a person or a team whose review is asked for. Login is empty for a team,
// and the rest is empty for a person.
type Reviewer struct {
	Login string
	Team  string // with the organization, such as "yourorg/backend"
	// TeamName is how the team is called, such as "Backend Team". It is empty when the
	// command does not ask for it.
	TeamName string
}

// Review is one review of a PR.
type Review struct {
	ID          string
	Author      string // a login, or empty when the account is deleted
	State       State
	SubmittedAt time.Time // zero while the review is a draft
	Commit      string    // the ID of the commit it is about, or empty when that is gone
}

// State is what a review says.
type State string

// The states of a review.
const (
	Approved         State = "approved"
	ChangesRequested State = "changes_requested"
	Commented        State = "commented"
	Dismissed        State = "dismissed"
	Pending          State = "pending" // a draft that only its author sees
)

// IsRequested says whether the review of the user is asked for, by name or through
// one of their teams. When the teams are nil, only a request by name is found.
func (pr PR) IsRequested(login string, teams *Teams) bool {
	return slices.ContainsFunc(pr.Requested, func(r Reviewer) bool {
		if r.Team != "" {
			return teams.has(r.Team)
		}
		return r.Login == login
	})
}

// IsReviewer says whether the user has reviewed the PR or is asked to, by name or
// through one of their teams. A draft review counts.
func (pr PR) IsReviewer(login string, teams *Teams) bool {
	_, reviewed := pr.reviewBy(login)
	return reviewed || pr.IsRequested(login, teams)
}

// ReviewState returns the state of the last review of this person, a draft included.
// It is empty when they have not reviewed the PR.
func (pr PR) ReviewState(login string) State {
	last, _ := pr.reviewBy(login)
	return last.State
}

// HasNewChanges says whether the PR changed after the last review of this person. It
// is false when there is none, or when the last one is a draft.
func (pr PR) HasNewChanges(login string) bool {
	last, _ := pr.reviewBy(login)
	return !last.SubmittedAt.IsZero() && pr.UpdatedAt.After(last.SubmittedAt)
}

// NeedsAction says whether the PR still waits for this person. It does not when they
// have approved it and nothing changed since.
func (pr PR) NeedsAction(login string) bool {
	return pr.ReviewState(login) != Approved || pr.HasNewChanges(login)
}

// WaitingSince says since when the PR waits for this person: since its last
// change, or since their own review when nothing changed after it, or since it
// was opened when they have not reviewed it. When the review was asked for is not
// known here.
func (pr PR) WaitingSince(login string) time.Time {
	last, reviewed := pr.reviewBy(login)
	switch {
	case !reviewed || last.SubmittedAt.IsZero():
		return pr.CreatedAt
	case pr.HasNewChanges(login):
		return pr.UpdatedAt
	}
	return last.SubmittedAt
}

// reviewBy returns the last review of a person in the list, drafts included. The
// approval rules go by the time of a review instead, which a draft does not have.
func (pr PR) reviewBy(login string) (Review, bool) {
	for _, r := range slices.Backward(pr.Reviews) {
		if r.Author == login {
			return r, true
		}
	}
	return Review{}, false
}
