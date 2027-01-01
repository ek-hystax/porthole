package review_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/ek-hystax/porthole/internal/review"
)

// The expected lists are what "prd" of gh-pr-tools prints. reviewers.sh in testdata/legacy
// makes them, from the cases of the approval rules and some of its own. Two of those look
// like mistakes of the old tool, and both are kept. Someone whose review is asked for again
// after they have approved the newest commit is in both lists, and when their approval is
// stale, they are only in the second one.
func TestTheReviewersMatchGhPrTools(t *testing.T) {
	t.Parallel()
	type account struct {
		Login string `json:"login"`
	}
	type legacyCase struct {
		Name string `json:"name"`
		// Teams has the members of the teams of the organization, by name.
		Teams map[string][]string `json:"teams"`
		PR    struct {
			Author         account `json:"author"`
			HeadRefOid     string  `json:"headRefOid"`
			ReviewRequests []struct {
				account
				Slug string `json:"slug"` // of a team, with the organization
			} `json:"reviewRequests"`
			Reviews []struct {
				Author      account   `json:"author"`
				State       string    `json:"state"`
				SubmittedAt time.Time `json:"submittedAt"` // null stays zero
				Commit      struct {
					Oid string `json:"oid"`
				} `json:"commit"`
			} `json:"reviews"`
		} `json:"pr"`
	}
	var cases, more []legacyCase
	readLegacy(t, "approval.cases.json", &cases)
	readLegacy(t, "reviewers.cases.json", &more)
	cases = append(cases, more...)
	type lists struct {
		Name     string   `json:"name"`
		Approved []string `json:"approved"`
		Waiting  []string `json:"waiting"`
	}
	var want []lists
	readLegacy(t, "reviewers.want.json", &want)
	if len(more) == 0 || len(cases) != len(want) {
		t.Fatalf("got %d cases and %d results, want the same number and some of their own", len(cases), len(want))
	}
	for i, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			t.Parallel()
			author, byApp := strings.CutPrefix(c.PR.Author.Login, "app/")
			pr := review.PR{Author: author, ByApp: byApp, Head: c.PR.HeadRefOid}
			members := map[string][]string{}
			for _, r := range c.PR.ReviewRequests {
				pr.Requested = append(pr.Requested, review.Reviewer{Login: r.Login, Team: r.Slug})
				if r.Slug != "" {
					members[r.Slug] = c.Teams[strings.TrimPrefix(r.Slug, "yourorg/")]
				}
			}
			for _, r := range c.PR.Reviews {
				pr.Reviews = append(pr.Reviews, review.Review{
					Author: r.Author.Login, State: review.State(strings.ToLower(r.State)), SubmittedAt: r.SubmittedAt, Commit: r.Commit.Oid,
				})
			}
			got := lists{Name: c.Name}
			approvers, awaited := pr.Reviewers(members)
			for _, a := range approvers {
				line := a.Login
				if a.Stale {
					line += " (stale)"
				}
				got.Approved = append(got.Approved, strings.TrimSpace(line))
			}
			for _, a := range awaited {
				reason := string(a.Reason)
				if a.Reason == review.AwaitedFromTeam {
					_, name, _ := strings.Cut(a.Team, "/")
					reason = "team:" + name
				}
				got.Waiting = append(got.Waiting, strings.TrimSpace(a.Login+" "+reason))
			}
			if diff := cmp.Diff(want[i], got, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("mismatch (-gh-pr-tools +porthole):\n%s", diff)
			}
		})
	}
}

// Without the members, the team stands for itself. Otherwise it could look as if
// everyone had approved.
func TestATeamWithoutKnownMembersIsAwaitedItself(t *testing.T) {
	t.Parallel()
	pr := review.PR{Requested: []review.Reviewer{{Team: "yourorg/web"}, {Team: "yourorg/ops"}, {Login: "ann"}, {Team: "yourorg/empty"}}}
	_, got := pr.Reviewers(map[string][]string{"yourorg/ops": {"ann", "bob"}, "yourorg/empty": nil})
	want := []review.Awaited{
		{Login: "ann", Reason: review.AwaitedRequested},
		{Team: "yourorg/web", Reason: review.AwaitedFromTeam},
		{Login: "bob", Team: "yourorg/ops", Reason: review.AwaitedFromTeam},
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

var (
	day      = func(d int) time.Time { return time.Date(2026, 12, d, 9, 0, 0, 0, time.UTC) }
	approval = func(login string, d int, commit string) review.Review {
		return review.Review{Author: login, State: review.Approved, SubmittedAt: day(d), Commit: commit}
	}
)

// This looks like a mistake of gh-pr-tools, whose comment says that the request takes the
// approval away. It is kept, so that both tools show the same lists.
func TestAnApproverWhoIsAskedAgainIsInBothLists(t *testing.T) {
	t.Parallel()
	pr := review.PR{Head: "new", Requested: []review.Reviewer{{Login: "ann"}}, Reviews: []review.Review{approval("ann", 1, "new")}}
	approvers, awaited := pr.Reviewers(nil)
	if !slices.Equal(approvers, []review.Approver{{Login: "ann"}}) || !slices.Equal(awaited, []review.Awaited{{Login: "ann", Reason: review.AwaitedRerequested}}) {
		t.Errorf("got %v and %v, want ann in both lists", approvers, awaited)
	}
}

// So does this. The approval still counts for the verdict.
func TestAStaleApproverWhoIsAskedAgainIsOnlyAwaited(t *testing.T) {
	t.Parallel()
	pr := review.PR{Head: "new", Requested: []review.Reviewer{{Login: "ann"}}, Reviews: []review.Review{approval("ann", 1, "old")}}
	approvers, awaited := pr.Reviewers(nil)
	if len(approvers) > 0 || !slices.Equal(awaited, []review.Awaited{{Login: "ann", Reason: review.AwaitedRerequested}}) {
		t.Errorf("got %v and %v, want ann only in the second list", approvers, awaited)
	}
	if verdict := pr.Approval(1).Verdict; verdict != review.VerdictApprovedStale {
		t.Errorf("verdict = %s, want %s", verdict, review.VerdictApprovedStale)
	}
}

func TestReviewers(t *testing.T) {
	t.Parallel()
	pr := review.PR{
		Author: "author", Head: "new",
		Requested: []review.Reviewer{{Team: "yourorg/web"}, {Login: "asked"}},
		Reviews: []review.Review{
			approval("late", 4, "new"), approval("stale", 2, "old"), approval("early", 1, "new"),
			{Author: "critic", State: review.ChangesRequested, SubmittedAt: day(3)},
			{Author: "asked", State: review.Commented, SubmittedAt: day(3)},
		},
	}
	approvers, awaited := pr.Reviewers(map[string][]string{"yourorg/web": {"author", "early", "asked", "member"}})
	if want := []review.Approver{{Login: "early"}, {Login: "stale", Stale: true}, {Login: "late"}}; !slices.Equal(approvers, want) {
		t.Errorf("approvers = %v, want %v in the order of their approvals", approvers, want)
	}
	want := []review.Awaited{
		{Login: "asked", Reason: review.AwaitedRerequested}, // and not for their comment too
		{Login: "member", Team: "yourorg/web", Reason: review.AwaitedFromTeam},
		{Login: "critic", Reason: review.AwaitedChangesRequested},
		{Login: "stale", Reason: review.AwaitedStale},
	}
	if !slices.Equal(awaited, want) {
		t.Errorf("awaited = %v, want %v", awaited, want)
	}
}
