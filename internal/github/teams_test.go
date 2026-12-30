package github_test

import (
	"encoding/json/v2"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/ek-hystax/porthole/internal/review"
)

// sentQuery is a request for GraphQL, with the query on one line.
type sentQuery struct {
	Query     string
	Variables map[string]any
}

// conversation is a fake GitHub that gives its answers in turn, and keeps what it
// was asked. An empty answer is an outage.
type conversation struct {
	answers []string
	sent    []sentQuery
}

func (c *conversation) RoundTrip(req *http.Request) (*http.Response, error) {
	defer req.Body.Close()
	var body sentQuery
	if err := json.UnmarshalRead(req.Body, &body, json.MatchCaseInsensitiveNames(true)); err != nil {
		return nil, err
	}
	body.Query = strings.Join(strings.Fields(body.Query), " ")
	c.sent = append(c.sent, body)
	if len(c.sent) > len(c.answers) {
		return nil, errors.New("there was one request too many")
	}
	if answer := c.answers[len(c.sent)-1]; answer != "" {
		return reply(200, answer)(req)
	}
	return reply(502, "")(req)
}

// These are the whole queries, because a wrong filter or page size gives an answer
// of the same form.
const (
	wantTeamsQuery = "query Teams($org: String!, $login: String!) { repositoryOwner(login: $org) { __typename ... on Organization { " +
		"teams(first: 100, userLogins: [$login]) { pageInfo { hasNextPage } nodes { combinedSlug " +
		"ancestors(first: 100) { nodes { combinedSlug } } " +
		"members(first: 100) { pageInfo { hasNextPage endCursor } nodes { login } } } } } } }"
	wantTeamMembersQuery = "query TeamMembers($org: String!, $team: String!, $after: String) { organization(login: $org) { team(slug: $team) { " +
		"members(first: 100, after: $after) { pageInfo { hasNextPage endCursor } nodes { login } } } } }"
)

// teamsAnswer is the answer to the first query for an organization.
func teamsAnswer(more, teams string) string {
	return `{"data": {"repositoryOwner": {"__typename": "Organization", "teams": {"pageInfo": {"hasNextPage": ` + more + `}, "nodes": [` + teams + `]}}}}`
}

// members is a page of members. next is the cursor after it, or "" on the last.
func members(next string, logins ...string) string {
	var nodes []string
	for _, login := range logins {
		nodes = append(nodes, `{"login": "`+login+`"}`)
	}
	more := "false"
	if next != "" {
		more = "true"
	}
	return `{"pageInfo": {"hasNextPage": ` + more + `, "endCursor": "` + next + `"}, "nodes": [` + strings.Join(nodes, ", ") + `]}`
}

func membersAnswer(page string) string {
	return `{"data": {"organization": {"team": {"members": ` + page + `}}}}`
}

func TestTeams(t *testing.T) {
	t.Parallel()
	web := `{"combinedSlug": "yourorg/web", "ancestors": {"nodes": []}, "members": ` + members("", "me", "cid") + `}`
	backend := `{"combinedSlug": "yourorg/backend", "ancestors": {"nodes": [{"combinedSlug": "yourorg/engineering"}, {"combinedSlug": "yourorg/everyone"}]},
		"members": ` + members("page-2", "ann") + `}`
	webTeam := review.Team{Name: "yourorg/web", Members: []string{"me", "cid"}}
	backendTeam := review.Team{
		Name: "yourorg/backend", Above: []string{"yourorg/engineering", "yourorg/everyone"}, Members: []string{"ann"}, MoreMembers: true,
	}
	tests := map[string]struct {
		answer string
		want   *review.Teams
	}{
		"two teams, one with more members than a page": {teamsAnswer("false", backend+", "+web), &review.Teams{List: []review.Team{backendTeam, webTeam}}},
		"no teams":                 {teamsAnswer("false", ""), &review.Teams{}},
		"more teams than one page": {teamsAnswer("true", web), &review.Teams{List: []review.Team{webTeam}, More: true}},
		// A repo can belong to a person.
		"no organization": {`{"data": {"repositoryOwner": {"__typename": "User"}}}`, &review.Teams{}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake := &conversation{answers: []string{tt.answer}}
			got, err := newClient(fake).Teams(t.Context(), "yourorg", "me")
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("teams (-want +got):\n%s", diff)
			}
			// It is always one request, however many members a team has.
			if diff := cmp.Diff([]sentQuery{{wantTeamsQuery, map[string]any{"org": "yourorg", "login": "me"}}}, fake.sent); diff != "" {
				t.Errorf("requests (-want +got):\n%s", diff)
			}
		})
	}
}

func TestLoadMembers(t *testing.T) {
	t.Parallel()
	page := func(team string, after any) sentQuery {
		return sentQuery{wantTeamMembersQuery, map[string]any{"org": "yourorg", "team": team, "after": after}}
	}
	first, last := membersAnswer(members("page-2", "ann", "bob")), membersAnswer(members("", "me"))
	whole := []string{"ann", "bob", "me"}
	tests := map[string]struct {
		answers []string
		backend []string // the members of the first team afterwards, or nil when it is unchanged
		failure string
		sent    []sentQuery
	}{
		"two pages": {[]string{first, last, last}, whole, "", []sentQuery{page("backend", nil), page("backend", "page-2"), page("ops", nil)}},
		"a page fails": {
			[]string{first, "", last},
			nil, "GitHub answered with 502 Bad Gateway",
			[]sentQuery{page("backend", nil), page("backend", "page-2"), page("ops", nil)},
		},
		"a team is null": {
			[]string{`{"data": {"organization": {"team": null}}}`, last},
			nil, "GitHub did not return every member: no reason given",
			[]sentQuery{page("backend", nil), page("ops", nil)},
		},
		"a page has an error": {
			[]string{`{"data": {"organization": {"team": {"members": ` + members("", "bob") + `}}}, "errors": [{"message": "Something went wrong"}]}`, last},
			nil, "GitHub did not return every member: Something went wrong",
			[]sentQuery{page("backend", nil), page("ops", nil)},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// The team in the middle is complete, so nothing is asked about it.
			web := review.Team{Name: "yourorg/web", Members: []string{"me", "cid"}}
			teams := &review.Teams{List: []review.Team{
				{Name: "yourorg/backend", Members: []string{"ann"}, MoreMembers: true},
				web,
				{Name: "yourorg/ops", Members: []string{"ann"}, MoreMembers: true},
			}}
			fake := &conversation{answers: tt.answers}
			failures := newClient(fake).LoadMembers(t.Context(), teams)

			backend, wantFailures := review.Team{Name: "yourorg/backend", Members: tt.backend}, map[string]string{}
			if tt.backend == nil {
				backend.Members, backend.MoreMembers = []string{"ann"}, true
				wantFailures["yourorg/backend"] = tt.failure
			}
			want := &review.Teams{List: []review.Team{backend, web, {Name: "yourorg/ops", Members: []string{"me"}}}}
			if diff := cmp.Diff(want, teams); diff != "" {
				t.Errorf("teams (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(wantFailures, failures); diff != "" {
				t.Errorf("failures (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(tt.sent, fake.sent); diff != "" {
				t.Errorf("requests (-want +got):\n%s", diff)
			}
		})
	}
}

// Someone whose teams are not known must not look like someone on no team.
func TestTeamsThatGitHubDoesNotGive(t *testing.T) {
	t.Parallel()
	tests := map[string]struct{ answer, want string }{
		"an outage": {"", "GitHub answered with 502 Bad Gateway"},
		"an owner that does not exist": {
			`{"data": {"repositoryOwner": null}}`, "GitHub has no organization or user yourorg",
		},
		"an owner that the token may not see": {
			`{"data": {"repositoryOwner": null}, "errors": [{"type": "FORBIDDEN", "message": "Use single sign-on"}]}`, "GitHub did not return every team: Use single sign-on",
		},
		"teams with an error": {
			`{"data": {"repositoryOwner": {"__typename": "Organization", "teams": {"nodes": []}}}, "errors": [{"message": "No access to a team"}]}`,
			"GitHub did not return every team: No access to a team",
		},
		"no list of teams":                    {`{"data": {"repositoryOwner": {"__typename": "Organization", "teams": null}}}`, "GitHub did not return every team: no reason given"},
		"a team that is null":                 {teamsAnswer("false", "null"), "GitHub did not return every team: no reason given"},
		"a team without a name":               {teamsAnswer("false", `{"ancestors": {"nodes": []}, "members": `+members("", "me")+`}`), "GitHub did not return every team: no reason given"},
		"a team without a list of people":     {teamsAnswer("false", `{"combinedSlug": "yourorg/web", "ancestors": {"nodes": []}, "members": null}`), "GitHub did not return every team: no reason given"},
		"a team that may be nested in others": {teamsAnswer("false", `{"combinedSlug": "yourorg/web", "ancestors": null, "members": `+members("", "me")+`}`), "GitHub did not return every team: no reason given"},
		"a member that is null":               {teamsAnswer("false", `{"combinedSlug": "yourorg/web", "ancestors": {"nodes": []}, "members": {"nodes": [null]}}`), "GitHub did not return every team: no reason given"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := newClient(&conversation{answers: []string{tt.answer}}).Teams(t.Context(), "yourorg", "me")
			if got != nil || err == nil || err.Error() != tt.want {
				t.Errorf("got %+v and the error %v, want no teams and %q", got, err, tt.want)
			}
		})
	}
}

func TestSearchPRsReadsWhoIsAsked(t *testing.T) {
	t.Parallel()
	const answer = `{"data": {"repository": {"nameWithOwner": "yourorg/backend"}, "viewer": {"login": "me"}, "search": {"pageInfo": {"hasNextPage": false}, "nodes": [
		{"number": 7, "reviewRequests": {"nodes": [{"requestedReviewer": {"login": "ann"}}, {"requestedReviewer": {"combinedSlug": "yourorg/web"}},
			{"requestedReviewer": {}}, {"requestedReviewer": null}]}}]}}}`
	found, err := newClient(reply(200, answer)).SearchPRs(t.Context(), "yourorg/backend", "is:open", 30)
	if err != nil || len(found.PRs) != 1 {
		t.Fatalf("got %+v and %v, want one PR", found, err)
	}
	if diff := cmp.Diff([]review.Reviewer{{Login: "ann"}, {Team: "yourorg/web"}}, found.PRs[0].Requested); diff != "" {
		t.Errorf("requested (-want +got):\n%s", diff)
	}
}
