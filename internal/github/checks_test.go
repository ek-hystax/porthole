package github_test

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"net/http"
	"regexp"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/ek-hystax/porthole/internal/review"
)

type legacyChecks struct {
	Name    string     `json:"name"`
	Request []string   `json:"request"`
	PRs     []legacyCI `json:"prs"` // without those that GitHub did not find
}

type legacyCI struct {
	Number     int            `json:"number"`
	State      review.CIState `json:"state"`
	FailedJobs []string       `json:"failedJobs"`
}

var checksPattern = regexp.MustCompile(`(\w+): pullRequest\(number: (\d+)\)|(commits|contexts)\((first|last): (\d+)\)`)

// TestChecksMatchGhPrTools gives both tools the same answers of GitHub. Both have
// to ask for the same lists and come to the same result. testdata/legacy/SOURCE
// says where the results of gh-pr-tools come from.
func TestChecksMatchGhPrTools(t *testing.T) {
	t.Parallel()
	var cases []struct {
		Name   string         `json:"name"`
		PRs    []int          `json:"prs"`
		Answer jsontext.Value `json:"answer"`
	}
	readLegacy(t, "checks.cases.json", &cases)
	var want []legacyChecks
	readLegacy(t, "checks.want.json", &want)
	if len(cases) == 0 || len(cases) != len(want) {
		t.Fatalf("got %d cases and %d results, want the same number and at least one", len(cases), len(want))
	}
	for i, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			t.Parallel()
			got := legacyChecks{Name: c.Name}
			client := newClient(roundTrip(func(req *http.Request) (*http.Response, error) {
				var body struct {
					Query     string            `json:"query"`
					Variables map[string]string `json:"variables"`
				}
				if err := json.UnmarshalRead(req.Body, &body); err != nil {
					t.Error(err)
				}
				if want := map[string]string{"owner": "yourorg", "name": "backend"}; !cmp.Equal(want, body.Variables) {
					t.Errorf("variables = %v, want %v", body.Variables, want)
				}
				for _, m := range checksPattern.FindAllStringSubmatch(body.Query, -1) {
					if m[1] != "" {
						got.Request = append(got.Request, m[1]+": "+m[2])
						continue
					}
					got.Request[len(got.Request)-1] += " " + m[3] + " " + m[4] + " " + m[5]
				}
				return reply(http.StatusOK, string(c.Answer))(req)
			}))
			var prs []review.PR
			for _, number := range c.PRs {
				prs = append(prs, review.PR{Number: number})
			}
			if _, err := client.LoadChecks(t.Context(), "yourorg/backend", prs); err != nil {
				t.Fatal(err)
			}
			for _, pr := range prs {
				if pr.Checks != nil {
					ci := pr.Checks.CI()
					got.PRs = append(got.PRs, legacyCI{pr.Number, ci.State, ci.Failed})
				}
			}
			if diff := cmp.Diff(want[i], got, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("mismatch (-gh-pr-tools +porthole):\n%s", diff)
			}
		})
	}
}

func TestACheckHasEveryField(t *testing.T) {
	t.Parallel()
	// GitHub answers with the fields it is asked for, and no others. The answer
	// below is fixed, so the query has to be the one it belongs to.
	const query = `query Checks($owner: String!, $name: String!) {
  repository(owner: $owner, name: $name) {
    pr7: pullRequest(number: 7) { headRefOid rollupCommits: commits(last: 1) { nodes { commit { statusCheckRollup { contexts(first: 100) { ...checks } } } } } }
  }
}
fragment checks on StatusCheckRollupContextConnection {
  pageInfo { hasNextPage }
  nodes {
    __typename
    ... on CheckRun { name status conclusion startedAt checkSuite { workflowRun { workflow { name } } } }
    ... on StatusContext { context state createdAt }
  }
}`
	const repository = `{"repository": {"pr7": {"headRefOid": "head-7", "rollupCommits": {"nodes": [{"commit": {"statusCheckRollup": {"contexts": {
		"pageInfo": {"hasNextPage": true},
		"nodes": [
			{"__typename": "CheckRun", "name": "test", "status": "COMPLETED", "conclusion": "TIMED_OUT", "startedAt": "2026-12-01T09:00:00Z",
				"checkSuite": {"workflowRun": {"workflow": {"name": "CI"}}}},
			{"__typename": "CheckRun", "name": "scan", "status": "QUEUED", "conclusion": null, "startedAt": null, "checkSuite": {"workflowRun": null}},
			{"__typename": "StatusContext", "context": "deploy/preview", "state": "PENDING", "createdAt": "2026-12-02T09:00:00Z"}
		]}}}}]}}}}`
	client := newClient(roundTrip(func(req *http.Request) (*http.Response, error) {
		var body struct {
			Query string `json:"query"`
		}
		if err := json.UnmarshalRead(req.Body, &body); err != nil {
			t.Error(err)
		}
		if diff := cmp.Diff(query, body.Query); diff != "" {
			t.Errorf("query (-want +got):\n%s", diff)
		}
		return reply(http.StatusOK, `{"data": `+repository+`}`)(req)
	}))
	prs := []review.PR{{Number: 7, Head: "head-7"}}
	if _, err := client.LoadChecks(t.Context(), "yourorg/backend", prs); err != nil {
		t.Fatal(err)
	}
	want := []review.PR{{Number: 7, Head: "head-7", Checks: &review.Checks{More: true, List: []review.Check{
		{Workflow: "CI", Name: "test", StartedAt: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC), Status: "completed", Conclusion: "timed_out"},
		{Name: "scan", Status: "queued"},
		{Name: "deploy/preview", StartedAt: time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC), State: "pending"},
	}}}}
	if diff := cmp.Diff(want, prs); diff != "" {
		t.Errorf("PRs (-want +got):\n%s", diff)
	}
}

// A lookup that failed must not read as "there are no checks", and checks from an
// earlier one would look like new ones.
func TestAFailedLookupLeavesNoChecks(t *testing.T) {
	t.Parallel()
	const noAccess = "Resource not accessible by personal access token"
	tests := map[string]struct {
		status     int
		body       string
		want       *review.Checks
		wantReason map[int]string
		fails      bool
	}{
		"the PR is null": {
			200, `{"data": {"repository": {"pr7": null}}, "errors": [
				{"path": ["repository", "pr8"], "message": "About another PR"}, {"path": ["repository", "pr7"], "message": "No access"}]}`,
			nil,
			map[int]string{7: "No access"},
			false,
		},
		"the PR is null and nothing says why": {
			200, `{"data": {"repository": {"pr7": null}}}`,
			nil,
			map[int]string{7: ""},
			false,
		},
		"the token may not read the checks": {
			200, `{"data": {"repository": {"pr7": {"headRefOid": "head-7", "rollupCommits": {"nodes": [{"commit": {"statusCheckRollup": null}}]}}}},
				"errors": [{"type": "FORBIDDEN", "path": ["repository", "pr7", "rollupCommits", "nodes", 0, "commit", "statusCheckRollup"], "message": "` + noAccess + `"}]}`,
			nil,
			map[int]string{7: noAccess},
			false,
		},
		"an error without a message": {
			200, `{"data": {"repository": {"pr7": {"headRefOid": "head-7", "rollupCommits": {"nodes": [{"commit": {"statusCheckRollup": null}}]}}}},
				"errors": [{"type": "FORBIDDEN", "path": ["repository", "pr7", "rollupCommits", "nodes", 0, "commit", "statusCheckRollup"]}]}`,
			nil,
			map[int]string{7: ""},
			false,
		},
		"the PR has a newer commit than its Head": {
			200, `{"data": {"repository": {"pr7": {"headRefOid": "head-8", "rollupCommits": {"nodes": [{"commit": {"statusCheckRollup": {"contexts": {"nodes": [
				{"__typename": "StatusContext", "context": "deploy", "state": "SUCCESS", "createdAt": "2026-12-01T09:00:00Z"}]}}}}]}}}}}`,
			nil,
			map[int]string{7: "a new commit was pushed during the lookup"},
			false,
		},
		"one check is null": {
			200, `{"data": {"repository": {"pr7": {"headRefOid": "head-7", "rollupCommits": {"nodes": [{"commit": {"statusCheckRollup": {"contexts": {"nodes": [
				null, {"__typename": "StatusContext", "context": "deploy", "state": "SUCCESS", "createdAt": "2026-12-01T09:00:00Z"}]}}}}]}}}}}`,
			nil,
			map[int]string{7: ""},
			false,
		},
		"the list of checks is null": {
			200, `{"data": {"repository": {"pr7": {"headRefOid": "head-7", "rollupCommits": {"nodes": [{"commit": {"statusCheckRollup": {"contexts": {"nodes": null}}}}]}}}}}`,
			nil,
			map[int]string{7: ""},
			false,
		},
		"the newest commit is null": {
			200, `{"data": {"repository": {"pr7": {"headRefOid": "head-7", "rollupCommits": {"nodes": [null]}}}}}`,
			nil,
			map[int]string{7: ""},
			false,
		},
		"the list of commits is null": {
			200, `{"data": {"repository": {"pr7": {"headRefOid": "head-7", "rollupCommits": null}}}}`,
			nil,
			map[int]string{7: ""},
			false,
		},
		"only another PR failed": {
			200, `{"data": {"repository": {"pr7": {"headRefOid": "head-7", "rollupCommits": {"nodes": [{"commit": {"statusCheckRollup": null}}]}}}},
				"errors": [{"path": ["repository", "pr8"], "message": "About another PR"}]}`,
			&review.Checks{},
			map[int]string{},
			false,
		},
		"the repo is null":  {200, `{"data": {"repository": null}}`, nil, nil, true},
		"the request fails": {502, "<html>", nil, nil, true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			prs := []review.PR{{Number: 7, Head: "head-7", Checks: &review.Checks{List: []review.Check{{Name: "old"}}}}}
			reasons, err := newClient(reply(tt.status, tt.body)).LoadChecks(t.Context(), "yourorg/backend", prs)
			if (err != nil) != tt.fails {
				t.Errorf("error = %v, want one: %v", err, tt.fails)
			}
			if diff := cmp.Diff([]review.PR{{Number: 7, Head: "head-7", Checks: tt.want}}, prs); diff != "" {
				t.Errorf("PRs (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(tt.wantReason, reasons); diff != "" {
				t.Errorf("reasons (-want +got):\n%s", diff)
			}
		})
	}
}

func TestNoPRsNeedNoRequestForChecks(t *testing.T) {
	t.Parallel()
	client := newClient(roundTrip(func(*http.Request) (*http.Response, error) {
		t.Error("there was a request")
		return nil, errors.New("no answer")
	}))
	if _, err := client.LoadChecks(t.Context(), "yourorg/backend", nil); err != nil {
		t.Error(err)
	}
}

func TestLoadChecksStopsWithTheContext(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	client := newClient(roundTrip(func(*http.Request) (*http.Response, error) {
		cancel()
		return nil, ctx.Err()
	}))
	if _, err := client.LoadChecks(ctx, "yourorg/backend", []review.PR{{Number: 7}}); !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want a canceled context", err)
	}
}
