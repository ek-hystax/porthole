package github_test

import (
	"encoding/json/v2"
	"net/http"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/ek-hystax/porthole/internal/review"
)

func TestLoadSizeAndMerge(t *testing.T) {
	t.Parallel()
	const query = `query SizeAndMerge($owner: String!, $name: String!) {
  repository(owner: $owner, name: $name) {
    pr7: pullRequest(number: 7) { headRefOid changedFiles additions deletions mergeable mergeStateStatus }
    pr8: pullRequest(number: 8) { headRefOid changedFiles additions deletions mergeable mergeStateStatus }
  }
}`
	const answer = `{"data": {"repository": {
		"pr7": {"headRefOid": "head-7", "changedFiles": 3, "additions": 40, "deletions": 5, "mergeable": "MERGEABLE", "mergeStateStatus": "BEHIND"},
		"pr8": {"headRefOid": "head-8", "changedFiles": 0, "additions": 0, "deletions": 0, "mergeable": "CONFLICTING", "mergeStateStatus": "DIRTY"}}}}`
	client := newClient(roundTrip(func(req *http.Request) (*http.Response, error) {
		var body struct {
			Query     string            `json:"query"`
			Variables map[string]string `json:"variables"`
		}
		if err := json.UnmarshalRead(req.Body, &body); err != nil {
			t.Error(err)
		}
		if diff := cmp.Diff(query, body.Query); diff != "" {
			t.Errorf("query (-want +got):\n%s", diff)
		}
		if want := map[string]string{"owner": "yourorg", "name": "backend"}; !cmp.Equal(want, body.Variables) {
			t.Errorf("variables = %v, want %v", body.Variables, want)
		}
		return reply(200, answer)(req)
	}))
	prs := []review.PR{{Number: 7, Head: "head-7"}, {Number: 8, Head: "head-8"}}
	failures, err := client.LoadSizeAndMerge(t.Context(), "yourorg/backend", prs)
	if err != nil || len(failures) > 0 {
		t.Fatalf("got the failures %v and the error %v, want none", failures, err)
	}
	want := []review.PR{
		{Number: 7, Head: "head-7", Size: &review.Size{Files: 3, Added: 40, Deleted: 5}, Merge: &review.Merge{Status: "behind"}},
		{Number: 8, Head: "head-8", Size: &review.Size{}, Merge: &review.Merge{Conflict: true, Status: "dirty"}},
	}
	if diff := cmp.Diff(want, prs); diff != "" {
		t.Errorf("PRs (-want +got):\n%s", diff)
	}
}

// A failure must not read as an empty PR, and what an earlier lookup found would look
// like something new.
func TestAFailedLookupLeavesNoSize(t *testing.T) {
	t.Parallel()
	const found = `{"headRefOid": "head-7", "changedFiles": 3, "additions": 40, "deletions": 5, "mergeable": "MERGEABLE", "mergeStateStatus": "CLEAN"}`
	tests := map[string]struct {
		status   int
		body     string
		failures map[int]string
		fails    bool
	}{
		"the PR is null": {
			200, `{"data": {"repository": {"pr7": null}}, "errors": [{"path": ["repository", "pr7"], "message": "No access"}]}`,
			map[int]string{7: "No access"},
			false,
		},
		"the PR is null without an error": {200, `{"data": {"repository": {"pr7": null}}}`, map[int]string{7: ""}, false},
		"an error beside the PR": {
			200, `{"data": {"repository": {"pr7": ` + found + `}}, "errors": [{"path": ["repository", "pr7", "mergeStateStatus"], "message": "Too slow"}]}`,
			map[int]string{7: "Too slow"},
			false,
		},
		"a new commit": {
			200, `{"data": {"repository": {"pr7": {"headRefOid": "head-8", "changedFiles": 3}}}}`,
			map[int]string{7: "a new commit was pushed during the lookup"},
			false,
		},
		"the repo is null":  {200, `{"data": {"repository": null}}`, nil, true},
		"the request fails": {502, "<html>", nil, true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			prs := []review.PR{{Number: 7, Head: "head-7", Size: &review.Size{Files: 1}, Merge: &review.Merge{Status: "clean"}}}
			failures, err := newClient(reply(tt.status, tt.body)).LoadSizeAndMerge(t.Context(), "yourorg/backend", prs)
			if (err != nil) != tt.fails {
				t.Errorf("error = %v, want one: %v", err, tt.fails)
			}
			if diff := cmp.Diff(tt.failures, failures); diff != "" {
				t.Errorf("failures (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff([]review.PR{{Number: 7, Head: "head-7"}}, prs); diff != "" {
				t.Errorf("PRs (-want +got):\n%s", diff)
			}
		})
	}
	// Without PRs there is nothing to ask for, and this answer would be an error.
	if _, err := newClient(reply(502, "")).LoadSizeAndMerge(t.Context(), "yourorg/backend", nil); err != nil {
		t.Errorf("without PRs: %v", err)
	}
}
