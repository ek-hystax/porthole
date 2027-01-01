package review

import (
	"slices"
	"strings"
)

// Approver is someone who has approved a PR.
type Approver struct {
	Login string // empty for a deleted account
	// Stale says that the approval is for an older commit than the newest one.
	Stale bool
}

// Awaited is someone who still has to approve a PR.
type Awaited struct {
	// Login is empty for a deleted account, and for a team whose members are not known.
	Login string
	// Team is set when the reason is AwaitedFromTeam: the team that they are asked through,
	// or the one whose members are not known. It has the organization in it.
	Team   string
	Reason AwaitedReason
}

// AwaitedReason says why someone still has to approve, in words for the user.
type AwaitedReason string

// The reasons. Three of them are the last review of someone.
const (
	AwaitedRequested   AwaitedReason = "requested"
	AwaitedRerequested AwaitedReason = "re-requested" // they have reviewed the PR before
	AwaitedFromTeam    AwaitedReason = "team"         // their team is asked, and they have not reviewed
	AwaitedStale       AwaitedReason = "stale approval"

	AwaitedChangesRequested AwaitedReason = "changes requested"
	AwaitedCommented        AwaitedReason = "commented"
	AwaitedDismissed        AwaitedReason = "dismissed"
)

// Reviewers returns who has approved the PR, in the order of their approvals, and who still
// has to. members has the members of the teams whose review is asked for, by the name of
// the team with its organization. A team that is not in it stands for itself.
//
// Someone with a stale approval is in both lists. So is an approver of the newest commit
// whose review is asked for again. But when the approval is stale and the review is asked
// for again, they are only in the second list.
func (pr PR) Reviewers(members map[string][]string) ([]Approver, []Awaited) {
	latest := map[string]Review{}
	reviews := pr.latestReviews()
	for _, r := range reviews {
		latest[r.Author] = r
	}

	var awaited []Awaited
	listed := map[string]bool{}
	wait := func(a Awaited) { // the first reason of each person counts
		if !listed[a.Login] {
			listed[a.Login] = true
			awaited = append(awaited, a)
		}
	}
	for _, asked := range pr.Requested {
		if asked.Team != "" {
			continue
		}
		reason := AwaitedRequested
		if _, reviewed := latest[asked.Login]; reviewed {
			reason = AwaitedRerequested
		}
		wait(Awaited{Login: asked.Login, Reason: reason})
	}
	for _, asked := range pr.Requested {
		if asked.Team == "" {
			continue
		}
		logins, known := members[asked.Team]
		if !known {
			awaited = append(awaited, Awaited{Team: asked.Team, Reason: AwaitedFromTeam})
		}
		for _, login := range logins {
			last, reviewed := latest[login]
			switch {
			case login == pr.Author && !pr.ByApp:
			case !reviewed:
				wait(Awaited{Login: login, Team: asked.Team, Reason: AwaitedFromTeam})
			case last.State != Approved:
				wait(Awaited{Login: login, Reason: reasonOf(last)})
			}
		}
	}
	for _, r := range reviews {
		if r.State != Approved {
			wait(Awaited{Login: r.Author, Reason: reasonOf(r)})
		}
	}

	var approvals []Review
	for _, r := range reviews {
		if r.State == Approved && r.Commit == pr.Head {
			approvals = append(approvals, r)
		}
	}
	for _, r := range reviews {
		if r.State == Approved && r.Commit != pr.Head && !listed[r.Author] {
			wait(Awaited{Login: r.Author, Reason: AwaitedStale})
			approvals = append(approvals, r)
		}
	}
	slices.SortStableFunc(approvals, func(a, b Review) int { return a.SubmittedAt.Compare(b.SubmittedAt) })
	var approvers []Approver
	for _, r := range approvals {
		approvers = append(approvers, Approver{Login: r.Author, Stale: r.Commit != pr.Head})
	}
	return approvers, awaited
}

// reasonOf is for a review that is no approval and no draft.
func reasonOf(r Review) AwaitedReason {
	return AwaitedReason(strings.ReplaceAll(string(r.State), "_", " "))
}

// Has says whether the approval of this person is from one of the teams. It is false when
// that is not known.
func (t *TeamApproval) Has(login string) bool {
	return t != nil && (slices.Contains(t.Approvers, login) || slices.Contains(t.StaleApprovers, login))
}
