package review_test

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/ek-hystax/porthole/internal/review"
)

func TestARequestToATeamIsOneToItsMembers(t *testing.T) {
	t.Parallel()
	mine := &review.Teams{List: []review.Team{
		{Name: "yourorg/web"},
		{Name: "yourorg/backend", Above: []string{"yourorg/engineering", "yourorg/everyone"}},
	}}
	tests := map[string]struct {
		asked review.Reviewer
		teams *review.Teams
		want  bool
	}{
		"me":                               {review.Reviewer{Login: "me"}, mine, true},
		"someone else":                     {review.Reviewer{Login: "ann"}, mine, false},
		"a team of mine":                   {review.Reviewer{Team: "yourorg/backend"}, mine, true},
		"a team that a team of mine is in": {review.Reviewer{Team: "yourorg/everyone"}, mine, true},
		"another team":                     {review.Reviewer{Team: "yourorg/ops"}, mine, false},
		"a team of another organization":   {review.Reviewer{Team: "otherorg/backend"}, mine, false},
		"a team, and I am on none":         {review.Reviewer{Team: "yourorg/backend"}, &review.Teams{}, false},
		"a team, and mine are not known":   {review.Reviewer{Team: "yourorg/backend"}, nil, false},
		"me, and my teams are not known":   {review.Reviewer{Login: "me"}, nil, true},
		"an app, which has neither":        {review.Reviewer{}, mine, false},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			pr := review.PR{Requested: []review.Reviewer{tt.asked}}
			if requested, reviewer := pr.IsRequested("me", tt.teams), pr.IsReviewer("me", tt.teams); requested != tt.want || reviewer != tt.want {
				t.Errorf("IsRequested() = %v, IsReviewer() = %v, want %v", requested, reviewer, tt.want)
			}
		})
	}
}

// Nobody has approved, so it does not matter who is on the teams.
func TestWithoutApprovalsTheTeamSplitIsKnown(t *testing.T) {
	t.Parallel()
	if diff := cmp.Diff(&review.TeamApproval{}, review.Approval{}.ByTeams(nil)); diff != "" {
		t.Errorf("mismatch (-want +got):\n%s", diff)
	}
	if got := (review.Approval{StaleApprovers: []string{"bob"}}).ByTeams(nil); got != nil {
		t.Errorf("with a stale approval: got %+v, want nil", got)
	}
}

func TestTheTeamSplitOfApprovals(t *testing.T) {
	t.Parallel()
	approval := review.Approval{Approvers: []string{"ann", "cid", "dan"}, StaleApprovers: []string{"bob", "eve"}}
	teams := &review.Teams{List: []review.Team{
		{Name: "yourorg/backend", Members: []string{"bob", "ann"}},
		{Name: "yourorg/web", Members: []string{"cid", "ann"}},
	}}
	tests := map[string]struct {
		teams *review.Teams
		want  *review.TeamApproval
	}{
		"two teams":           {teams, &review.TeamApproval{Approvers: []string{"ann", "cid"}, StaleApprovers: []string{"bob"}}},
		"no teams":            {&review.Teams{}, &review.TeamApproval{}},
		"teams are not known": {nil, nil},
		"more teams":          {&review.Teams{More: true}, &review.TeamApproval{More: true}},
		"more members": {
			&review.Teams{List: []review.Team{{Name: "yourorg/web", Members: []string{"cid"}, MoreMembers: true}}},
			&review.TeamApproval{Approvers: []string{"cid"}, More: true},
		},
		"more members, and only a stale approver is missing": {
			&review.Teams{List: []review.Team{{Name: "yourorg/web", Members: []string{"ann", "cid", "dan", "eve"}, MoreMembers: true}}},
			&review.TeamApproval{Approvers: []string{"ann", "cid", "dan"}, StaleApprovers: []string{"eve"}, More: true},
		},
		// Whoever is missing cannot be one of the approvers.
		"more members, and every approver is known": {
			&review.Teams{List: []review.Team{{Name: "yourorg/web", Members: []string{"ann", "bob", "cid", "dan", "eve"}, MoreMembers: true}}, More: true},
			&review.TeamApproval{Approvers: []string{"ann", "cid", "dan"}, StaleApprovers: []string{"bob", "eve"}},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if diff := cmp.Diff(tt.want, approval.ByTeams(tt.teams), emptyIsNil); diff != "" {
				t.Errorf("mismatch (-want +got):\n%s", diff)
			}
		})
	}
}
