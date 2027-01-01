package github_test

import (
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/ek-hystax/porthole/internal/github"
	"github.com/ek-hystax/porthole/internal/review"
)

const (
	wantPRQuery = "query PR($owner: String!, $name: String!, $number: Int!, $after: String) { repository(owner: $owner, name: $name) { nameWithOwner " +
		"pullRequest(number: $number) { number title url isDraft createdAt updatedAt headRefName headRefOid baseRefName author { __typename login } " +
		"reviewRequests(first: 100) { nodes { requestedReviewer { ... on User { login } ... on Team { combinedSlug } } } } " +
		"reviews(first: 100, after: $after) { pageInfo { hasNextPage endCursor } nodes { id state submittedAt author { login } commit { oid } } } } } viewer { login } }"
	wantPRsOfBranchQuery = "query PRsOfBranch($owner: String!, $name: String!, $branch: String!) { repository(owner: $owner, name: $name) { nameWithOwner " +
		"pullRequests(headRefName: $branch, states: OPEN, first: 100, orderBy: {field: CREATED_AT, direction: ASC}) { nodes { number title } } } }"
)

// onePR is the answer about PR 7, with one page of its reviews.
func onePR(next, reviews string) string {
	more := "false"
	if next != "" {
		more = "true"
	}
	return `{"data": {"viewer": {"login": "your-login"}, "repository": {"nameWithOwner": "yourorg/backend", "pullRequest": {
		"number": 7, "title": "Raise the limits", "url": "https://github.com/yourorg/backend/pull/7", "isDraft": false,
		"createdAt": "2026-12-01T09:00:00Z", "updatedAt": "2026-12-03T09:00:00Z", "headRefName": "limits", "headRefOid": "new", "baseRefName": "main",
		"author": {"__typename": "User", "login": "ann"},
		"reviewRequests": {"nodes": [{"requestedReviewer": {"login": "bob"}}, {"requestedReviewer": {}}, {"requestedReviewer": {"combinedSlug": "yourorg/web"}}]},
		"reviews": {"pageInfo": {"hasNextPage": ` + more + `, "endCursor": "` + next + `"}, "nodes": [` + reviews + `]}}}}}`
}

// gh reads every review for one PR, and the newest ones are on the last page.
func TestPRHasEveryReview(t *testing.T) {
	t.Parallel()
	server := &conversation{answers: []string{
		onePR("cursor-1", `{"id": "review-1", "state": "APPROVED", "submittedAt": "2026-12-02T09:00:00Z", "author": {"login": "bob"}, "commit": {"oid": "old"}}`),
		onePR("", `{"id": "review-2", "state": "CHANGES_REQUESTED", "submittedAt": "2026-12-02T10:00:00Z", "author": null, "commit": null}`),
	}}
	got, err := newClient(server).PR(t.Context(), "yourorg/backend", 7)
	if err != nil {
		t.Fatal(err)
	}
	at := func(day, hour int) time.Time { return time.Date(2026, 12, day, hour, 0, 0, 0, time.UTC) }
	want := github.OnePR{Viewer: "your-login", Base: "main", PR: review.PR{
		Number: 7, Title: "Raise the limits", URL: "https://github.com/yourorg/backend/pull/7", Branch: "limits", Author: "ann",
		CreatedAt: at(1, 9), UpdatedAt: at(3, 9), Head: "new",
		Requested: []review.Reviewer{{Login: "bob"}, {Team: "yourorg/web"}},
		Reviews: []review.Review{
			{ID: "review-1", Author: "bob", State: review.Approved, SubmittedAt: at(2, 9), Commit: "old"},
			{ID: "review-2", State: review.ChangesRequested, SubmittedAt: at(2, 10)},
		},
	}}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("PR (-want +got):\n%s", diff)
	}
	variables := func(after any) map[string]any {
		return map[string]any{"owner": "yourorg", "name": "backend", "number": 7.0, "after": after}
	}
	if diff := cmp.Diff([]sentQuery{{wantPRQuery, variables(nil)}, {wantPRQuery, variables("cursor-1")}}, server.sent); diff != "" {
		t.Errorf("requests (-want +got):\n%s", diff)
	}
}

func TestPRErrors(t *testing.T) {
	t.Parallel()
	const missing = `"errors": [{"type": "NOT_FOUND", "path": ["repository", "pullRequest"], "message": "Could not resolve to a PullRequest with the number of 7."}]`
	for name, tt := range map[string]struct {
		answers []string
		want    string
	}{
		"no such PR":                 {[]string{`{"data": {"viewer": {"login": "your-login"}, "repository": {"nameWithOwner": "yourorg/backend", "pullRequest": null}}, ` + missing + `}`}, "yourorg/backend has no PR #7"},
		"no such PR, without a word": {[]string{`{"data": {"viewer": {"login": "your-login"}, "repository": {"nameWithOwner": "yourorg/backend", "pullRequest": null}}}`}, "yourorg/backend has no PR #7"},
		"a PR that fails": {
			[]string{`{"data": {"viewer": {"login": "your-login"}, "repository": {"nameWithOwner": "yourorg/backend", "pullRequest": null}}, "errors": [{"path": ["repository", "pullRequest"], "message": "Too slow"}]}`},
			"GitHub did not return everything about #7: Too slow",
		},
		"a part that fails":         {[]string{strings.TrimSuffix(onePR("", ""), "}") + `, "errors": [{"path": ["repository", "pullRequest", "reviewRequests", "nodes", 0, "requestedReviewer"], "message": "No access"}]}`}, "GitHub did not return everything about #7: No access"},
		"a part that is not found":  {[]string{strings.TrimSuffix(onePR("", ""), "}") + `, "errors": [{"type": "NOT_FOUND", "path": ["repository", "pullRequest", "reviewRequests", "nodes", 0, "requestedReviewer"], "message": "No access"}]}`}, "GitHub did not return everything about #7: No access"},
		"a later page that fails":   {[]string{onePR("cursor-1", ""), ""}, "502 Bad Gateway"},
		"no such repo":              {[]string{`{"data": {"viewer": {"login": "your-login"}, "repository": null}, "errors": [{"type": "NOT_FOUND", "path": ["repository"], "message": "Could not resolve to a Repository"}]}`}, "GitHub has no repo yourorg/backend, or "},
		"a repo without access":     {[]string{`{"data": {"viewer": {"login": "your-login"}, "repository": null}, "errors": [{"type": "FORBIDDEN", "path": ["repository"], "message": "Use single sign-on"}]}`}, "about #7: Use single sign-on"},
		"a repo with another name":  {[]string{strings.Replace(onePR("", ""), "yourorg/backend", "neworg/server", 1)}, "the repo yourorg/backend is now neworg/server. Change it in the config file"},
		"nobody the token is about": {[]string{strings.Replace(onePR("", ""), "your-login", "", 1)}, "GitHub did not say who "},
		"an outage":                 {[]string{""}, "502 Bad Gateway"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := newClient(&conversation{answers: tt.answers}).PR(t.Context(), "yourorg/backend", 7)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("got %+v and the error %v, want one with %q", got, err, tt.want)
			}
		})
	}
}

func TestPRsOfBranch(t *testing.T) {
	t.Parallel()
	server := &conversation{answers: []string{`{"data": {"repository": {"nameWithOwner": "yourorg/backend", "pullRequests": {"nodes": [{"number": 7, "title": "One"}, {"number": 8, "title": "Two"}]}}}}`}}
	got, err := newClient(server).PRsOfBranch(t.Context(), "yourorg/backend", "fix/limits")
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff([]review.PR{{Number: 7, Title: "One"}, {Number: 8, Title: "Two"}}, got); diff != "" {
		t.Errorf("PRs (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]sentQuery{{wantPRsOfBranchQuery, map[string]any{"owner": "yourorg", "name": "backend", "branch": "fix/limits"}}}, server.sent); diff != "" {
		t.Errorf("requests (-want +got):\n%s", diff)
	}
	for answer, want := range map[string]string{
		"":                               "502 Bad Gateway",
		`{"data": {"repository": null}}`: "GitHub has no repo yourorg/backend",
		`{"data": {"repository": {"nameWithOwner": "yourorg/backend", "pullRequests": null}}, "errors": [{"path": ["repository", "pullRequests"], "message": "Too slow"}]}`: "GitHub did not return every PR: Too slow",
		`{"data": {"repository": {"nameWithOwner": "yourorg/backend", "pullRequests": null}}}`:                                                                              "GitHub did not return every PR",
	} {
		if got, err := newClient(&conversation{answers: []string{answer}}).PRsOfBranch(t.Context(), "yourorg/backend", "fix/limits"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("got %v and the error %v, want one with %q", got, err, want)
		}
	}
}

func TestMembersOfTeams(t *testing.T) {
	t.Parallel()
	server := &conversation{answers: []string{membersAnswer(members("cursor-1", "ann")), membersAnswer(members("", "bob"))}}
	got, failures := newClient(server).MembersOf(t.Context(), []string{"yourorg/web"})
	if diff := cmp.Diff(map[string][]string{"yourorg/web": {"ann", "bob"}}, got); diff != "" || len(failures) > 0 {
		t.Errorf("failures = %v, members (-want +got):\n%s", failures, diff)
	}
	// An empty team is known, and one that GitHub does not show is not.
	got, failures = newClient(&conversation{answers: []string{membersAnswer(members(""))}}).MembersOf(t.Context(), []string{"yourorg/web"})
	if logins, known := got["yourorg/web"]; !known || len(logins) > 0 || len(failures) > 0 {
		t.Errorf("got %v and the failures %v, want a team without members", got, failures)
	}
	got, failures = newClient(reply(200, `{"data": {"organization": {"team": null}}}`)).MembersOf(t.Context(), []string{"yourorg/web", "yourorg/ops"})
	if names := slices.Sorted(maps.Keys(failures)); len(got) > 0 || !slices.Equal(names, []string{"yourorg/ops", "yourorg/web"}) {
		t.Errorf("got %v and the failures %v, want both teams to fail", got, failures)
	}
}
