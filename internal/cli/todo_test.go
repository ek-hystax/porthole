package cli_test

import (
	"context"
	"encoding/json/v2"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/ek-hystax/porthole/internal/replay"
)

const (
	todoConfig = `
github: {token: fake-config-token}
profiles: {backend: {repo: yourorg/backend, username: your-login}}
`
	todoConfigWithDrafts = "preferences: {include_drafts: true}\n" + todoConfig
)

// todoMachine is a machine whose GitHub answers with a recording. The
// recordings of todo are written by hand, in the form of real answers.
func todoMachine(t *testing.T, config, recording string) *machine {
	t.Helper()
	m := newMachine(t, config)
	m.http = replay.New(t, filepath.Join("testdata", "recordings", recording))
	return m
}

// The stored document is what gh-pr-tools at commit 7419548 printed, through gh
// 2.96, for the same answers of GitHub. Only its generatedAt is changed, to the
// time of this test. So do not store the output of Porthole there: get a new
// document from gh-pr-tools. When the user watches their own login, gh-pr-tools
// prints the same with watched as true for every thread.
//
// The user is on two teams, and one of them is nested in "everyone". PR 101 is in the
// search for the user and in one for a team, and PR 109 in those for both teams.
// PR 108 asks only one team. PR 103 asks "everyone", and PR 105 a team of others.
//
// In the answers, PR 101 has a second page of threads. PR 102 is missing, and the
// second page of PR 103 fails. PR 106 has a thread without comments and one whose
// last comment GitHub could not give.
func TestTodoJSONMatchesGhPrTools(t *testing.T) {
	t.Parallel()
	stored, err := os.ReadFile(filepath.Join("testdata", "golden", "todo.json"))
	if err != nil {
		t.Fatal(err)
	}
	tests := map[string]struct{ watch, want string }{
		"nobody is watched":   {"[]", string(stored)},
		"someone is watched":  {"[some-bot]", string(stored)},
		"the user is watched": {`["Your-Login[bot]"]`, strings.ReplaceAll(string(stored), `"watched": false`, `"watched": true`)},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := todoMachine(t, `
github: {token: fake-config-token}
profiles: {backend: {repo: yourorg/backend, approval_threshold: 2, thread_watch_users: `+tt.watch+`}}
`, "todo")
			m.now = time.Date(2026, 12, 29, 14, 0, 0, 999, time.FixedZone("", 2*60*60))
			got := m.run(t, "todo", "--json", "--profile", "backend")
			want := "prt: warning: GitHub did not return the review threads of #102: Could not resolve to a PullRequest with the number of 102.\n" +
				"prt: warning: some review threads may be missing or wrong, because GitHub did not return everything about #103: Something went wrong\n"
			if got.code != 0 || got.stderr != want {
				t.Fatalf("exit code = %d, stderr = %q, want 0 and %q", got.code, got.stderr, want)
			}
			if diff := cmp.Diff(decode(t, tt.want), decode(t, got.stdout)); diff != "" {
				t.Errorf("document mismatch (-gh-pr-tools +porthole):\n%s", diff)
			}
			if strings.Count(got.stdout, "\n") != 1 || !strings.HasSuffix(got.stdout, "\n") {
				t.Errorf("stdout = %q, want one line", got.stdout)
			}
		})
	}
}

// inTurn is a fake GitHub that gives each answer once. An empty one is an outage.
type inTurn []string

func (a *inTurn) RoundTrip(req *http.Request) (*http.Response, error) {
	defer req.Body.Close()
	if len(*a) == 0 {
		return nil, errors.New("there was one request too many")
	}
	r := response{http.StatusOK, "repo, read:org", (*a)[0]}
	if *a = (*a)[1:]; r.body == "" {
		r.status = http.StatusBadGateway
	}
	return answers{"fake-config-token": r}.RoundTrip(req)
}

// roundTrip is a fake GitHub that is one function.
type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

// searchAnswer is what GitHub answers to the search of todo.
func searchAnswer(prs ...string) string {
	return `{"data": {"repository": {"nameWithOwner": "yourorg/backend"}, "viewer": {"login": "your-login"},
		"search": {"pageInfo": {"hasNextPage": false}, "nodes": [` + strings.Join(prs, ", ") + `]}}}`
}

// searchedPR is a PR in that answer. moreReviews is true or false.
func searchedPR(number, requested, moreReviews string) string {
	return `{"number": ` + number + `, "createdAt": "2026-12-01T09:00:00Z", "updatedAt": "2026-12-01T09:00:00Z",
		"reviewRequests": {"nodes": [{"requestedReviewer": {"login": "` + requested + `"}}]},
		"reviews": {"pageInfo": {"hasNextPage": ` + moreReviews + `}, "nodes": []}}`
}

// noTeams is what GitHub answers when the user is on no team.
const noTeams = `{"data": {"repositoryOwner": {"__typename": "Organization", "teams": {"pageInfo": {"hasNextPage": false}, "nodes": []}}}}`

// The rest of the document is still of use, and null says what is missing.
func TestTodoWithoutAnyThreads(t *testing.T) {
	t.Parallel()
	m := newMachine(t, todoConfig)
	m.http = &inTurn{searchAnswer(searchedPR("101", "your-login", "false"), searchedPR("102", "your-login", "false")), noTeams, ""}
	got := m.run(t, "todo", "--json", "-p", "backend")
	if got.code != 0 || strings.Count(got.stdout, `"threads":null,"threadsTruncated":false`) != 2 {
		t.Errorf("got %+v, want success and two PRs with null for the threads", got)
	}
	if want := "prt: warning: the review threads are missing: GitHub answered with 502 Bad Gateway\n"; got.stderr != want {
		t.Errorf("stderr = %q, want %q", got.stderr, want)
	}
}

// The document only says that the list is cut, as it does for a PR with more
// threads than are looked at. A thread of the user can be on the page that failed.
func TestTodoSaysWhyThreadsAreMissing(t *testing.T) {
	t.Parallel()
	const (
		more    = `{"reviewThreads": {"pageInfo": {"hasNextPage": true, "endCursor": "abc"}, "nodes": []}}`
		limited = `"errors": [{"type": "RATE_LIMITED", "message": "API rate limit exceeded"}]`
	)
	tests := map[string]struct {
		answers []string
		want    string
	}{
		"a later request fails": {
			[]string{`{"data": {"repository": {"pr101": ` + more + `, "pr102": ` + more + `}}}`, ""},
			"some review threads may be missing or wrong, because GitHub did not return everything about #101, #102: GitHub answered with 502 Bad Gateway",
		},
		"a later page is null": {
			[]string{`{"data": {"repository": {"pr101": ` + more + `, "pr102": ` + more + `}}}`, `{"data": {"repository": {"t101": null, "t102": null}}, ` + limited + `}`},
			"some review threads may be missing or wrong, because GitHub did not return everything about #101, #102: API rate limit exceeded",
		},
		"the PRs are null": {
			[]string{`{"data": {"repository": {"pr101": null, "pr102": null}}, ` + limited + `}`},
			"GitHub did not return the review threads of #101, #102: API rate limit exceeded",
		},
		// The thread is there without its last comment, which could be an answer.
		"an error about a part of a thread": {
			[]string{`{"data": {"repository": {"pr101": {"reviewThreads": {"pageInfo": {"hasNextPage": false}, "nodes": [
				{"id": "thread-1", "comments": {"totalCount": 2, "nodes": [{"author": {"login": "your-login"}}]}, "lastComments": null}]}},
				"pr102": {"reviewThreads": {"pageInfo": {"hasNextPage": false}, "nodes": []}}}},
				"errors": [{"path": ["repository", "pr101", "reviewThreads", "nodes", 0, "lastComments"], "message": "Too slow"}]}`},
			"some review threads may be missing or wrong, because GitHub did not return everything about #101: Too slow",
		},
		"GitHub gives no reason": {
			[]string{`{"data": {"repository": {"pr101": null, "pr102": null}}}`},
			"GitHub did not return the review threads of #101, #102",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newMachine(t, todoConfig)
			requests := inTurn(append([]string{searchAnswer(searchedPR("101", "your-login", "false"), searchedPR("102", "your-login", "false")), noTeams}, tt.answers...))
			m.http = &requests
			got := m.run(t, "todo", "--json", "-p", "backend")
			if want := "prt: warning: " + tt.want + "\n"; got.code != 0 || got.stderr != want || len(requests) > 0 {
				t.Errorf("got %+v and %d answers left, want success and the warning %q", got, len(requests), want)
			}
		})
	}
}

func TestTodoWithNothingToReview(t *testing.T) {
	t.Parallel()
	got := todoMachine(t, todoConfig, "todo-empty").run(t, "todo", "--json", "-p", "backend")
	if got.code != 0 || got.stderr != "" || !strings.HasSuffix(got.stdout, `"prs":[]}`+"\n") {
		t.Errorf("got %+v, want success and an empty list", got)
	}
}

func TestTodoDrafts(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		config    string
		args      []string
		recording string
		want      []float64
	}{
		"left out":                      {todoConfig, nil, "todo-ready", []float64{101}},
		"with the flag":                 {todoConfig, []string{"--include-drafts"}, "todo-drafts", []float64{101, 110}},
		"with the short flag":           {todoConfig, []string{"-d"}, "todo-drafts", []float64{101, 110}},
		"with the preference":           {todoConfigWithDrafts, nil, "todo-drafts", []float64{101, 110}},
		"the flag beats the preference": {todoConfigWithDrafts, []string{"--include-drafts=false"}, "todo-ready", []float64{101}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := todoMachine(t, tt.config, tt.recording).run(t, append([]string{"todo", "--json", "-p", "backend"}, tt.args...)...)
			if got.code != 0 || got.stderr != "" {
				t.Fatalf("exit code = %d, stderr = %q, want 0 and no stderr", got.code, got.stderr)
			}
			document, _ := decode(t, got.stdout).(map[string]any)
			prs, _ := document["prs"].([]any)
			var numbers []float64
			for _, item := range prs {
				pr, _ := item.(map[string]any)
				number, _ := pr["number"].(float64)
				numbers = append(numbers, number)
				if draft := number == 110; pr["isDraft"] != draft {
					t.Errorf("isDraft of %v = %v, want %v", number, pr["isDraft"], draft)
				}
			}
			if !slices.Equal(numbers, tt.want) {
				t.Errorf("PRs = %v, want %v", numbers, tt.want)
			}
		})
	}
}

// The threads are missing here too, and a script must not take that for a failed
// lookup.
func TestTodoStoppedDuringTheThreadLookupPrintsNothing(t *testing.T) {
	t.Parallel()
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	search := &inTurn{searchAnswer(searchedPR("101", "your-login", "false")), noTeams}
	m := newMachine(t, todoConfig)
	m.ctx = ctx
	m.http = roundTrip(func(req *http.Request) (*http.Response, error) {
		if len(*search) == 0 {
			stop()
			return nil, ctx.Err()
		}
		return search.RoundTrip(req)
	})
	got := m.run(t, "todo", "--json", "-p", "backend")
	if want := (result{1, "", "prt: look up the review threads: context canceled\n"}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

// A script must not take a cut list for a whole one.
func TestTodoSaysWhenThereAreMorePRs(t *testing.T) {
	t.Parallel()
	got := todoMachine(t, todoConfig, "todo-more").run(t, "todo", "--json", "-p", "backend")
	if got.code != 0 || !strings.Contains(got.stdout, `"number":101`) {
		t.Errorf("got %+v, want success and the PR", got)
	}
	if want := "prt: warning: more than 30 open PRs involve you. Only the 30 oldest are looked at, so newer ones may be missing\n"; got.stderr != want {
		t.Errorf("stderr = %q, want %q", got.stderr, want)
	}
}

// GitHub searches as the owner of the token and ignores the case of a login. A
// username in another case must not hide every PR.
func TestTodoIgnoresTheCaseOfTheUsername(t *testing.T) {
	t.Parallel()
	config := strings.Replace(todoConfig, "your-login", "Your-Login", 1)
	got := todoMachine(t, config, "todo-ready").run(t, "todo", "--json", "-p", "backend")
	if got.code != 0 || got.stderr != "" {
		t.Fatalf("exit code = %d, stderr = %q, want 0 and no stderr", got.code, got.stderr)
	}
	for _, text := range []string{`"viewer":"your-login"`, `"number":101`, `"requestedFromMe":true`} {
		if !strings.Contains(got.stdout, text) {
			t.Errorf("the document lacks %s:\n%s", text, got.stdout)
		}
	}
}

// The newest reviews are the ones that are missing, so the approvals can be
// wrong. When the user's own review is one of them, the PR is not listed.
func TestTodoSaysWhenAPRHasMoreReviews(t *testing.T) {
	t.Parallel()
	noThreads := `{"reviewThreads": {"pageInfo": {"hasNextPage": false}, "nodes": []}}`
	m := newMachine(t, todoConfig)
	m.http = &inTurn{
		searchAnswer(searchedPR("101", "your-login", "true"), searchedPR("102", "your-login", "false"), searchedPR("103", "ann", "true")),
		noTeams,
		`{"data": {"repository": {"pr101": ` + noThreads + `, "pr102": ` + noThreads + `}}}`,
	}
	got := m.run(t, "todo", "--json", "-p", "backend")
	if got.code != 0 || !strings.Contains(got.stdout, `"number":101`) || strings.Contains(got.stdout, `"number":103`) {
		t.Errorf("got %+v, want success, with PR 101 and without PR 103", got)
	}
	if want := "prt: warning: only the first 100 reviews of a PR are looked at, and these have more: #101, #103. Their approvals may be wrong, and one that you reviewed may be missing\n"; got.stderr != want {
		t.Errorf("stderr = %q, want %q", got.stderr, want)
	}
}

func TestTodoFlagConflicts(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		args []string
		want string
	}{
		"--watch":                 {[]string{"--watch"}, "--watch"},
		"--watch with a value":    {[]string{"--watch=5m"}, "--watch"},
		"--watch and an argument": {[]string{"--watch", "5m"}, "--watch"},
		"-w":                      {[]string{"-w"}, "--watch"},
		"--long":                  {[]string{"--long"}, "--long"},
		"--short-links":           {[]string{"--short-links"}, "--short-links"},
		"--short-labels":          {[]string{"--short-labels"}, "--short-labels"},
		"all of them":             {[]string{"-w", "-S", "-s", "-l"}, "--long, --short-links, --short-labels, --watch"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := newMachine(t, todoConfig).run(t, append([]string{"todo", "--json"}, tt.args...)...)
			if want := (result{1, "", "prt: --json cannot be combined with " + tt.want + "\n"}); got != want {
				t.Errorf("got %+v, want %+v", got, want)
			}
		})
	}
}

// Preferences are for the table, so they are no conflict.
func TestTodoJSONIgnoresTablePreferences(t *testing.T) {
	t.Parallel()
	config := "preferences: {short_links: true, short_labels: true, watch_interval: 1m}\n" + todoConfig
	got := todoMachine(t, config, "todo-empty").run(t, "todo", "--json", "--long=false", "-p", "backend")
	if got.code != 0 || got.stderr != "" {
		t.Errorf("got %+v, want success", got)
	}
}

func TestTodoCannotRefreshYet(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"--watch"}, {"-w"}, {"--watch=5m"}, {"--watch", "5m"}, {"--long", "--watch"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			t.Parallel()
			got := newMachine(t, todoConfig).run(t, append([]string{"todo"}, args...)...)
			want := result{1, "", "prt: todo cannot refresh its table yet. Run it without --watch\n"}
			if got != want {
				t.Errorf("got %+v, want %+v", got, want)
			}
		})
	}
}

func TestTodoTakesNoArguments(t *testing.T) {
	t.Parallel()
	got := newMachine(t, todoConfig).run(t, "todo", "--json", "123")
	if got.code != 1 || got.stdout != "" || !strings.Contains(got.stderr, "123") {
		t.Errorf("got %+v, want an error that names the argument", got)
	}
}

// A failed command prints no part of a document.
func TestTodoErrors(t *testing.T) {
	t.Parallel()
	answer := func(body string) answers {
		return answers{"fake-config-token": {200, "repo, read:org", body}}
	}
	tests := map[string]struct {
		http answers
		want string
	}{
		"a rejected token": {answers{}, "GitHub rejected the token"},
		"no data":          {answer(`{"errors": [{"message": "Something went wrong"}]}`), "Something went wrong"},
		"data with an error": {
			answer(`{"data": {"search": {"pageInfo": {"hasNextPage": false}, "nodes": [null]}}, "errors": [{"type": "FORBIDDEN", "message": "No access to one PR"}]}`),
			"GitHub did not return every PR: No access to one PR",
		},
		"data cut short by a rate limit": {
			answer(`{"data": {"search": {"pageInfo": {"hasNextPage": false}, "nodes": []}}, "errors": [{"type": "RATE_LIMITED", "message": "API rate limit exceeded"}]}`),
			"API rate limit exceeded",
		},
		// GitHub finds no PRs in these repos, and gives no error for the search.
		"a repo that is not there": {
			answer(`{"data": {"repository": null, "viewer": {"login": "your-login"}, "search": {"pageInfo": {"hasNextPage": false}, "nodes": []}},
				"errors": [{"type": "NOT_FOUND", "path": ["repository"], "message": "Could not resolve to a Repository"}]}`),
			`GitHub has no repo yourorg/backend, or the token from the top-level "github" block of the config file has no access to it`,
		},
		"a repo that is missing without an error": {
			answer(`{"data": {"repository": null, "viewer": {"login": "your-login"}, "search": {"pageInfo": {"hasNextPage": false}, "nodes": []}}}`),
			"GitHub has no repo yourorg/backend",
		},
		"a repo with a new name": {
			answer(`{"data": {"repository": {"nameWithOwner": "neworg/server"}, "viewer": {"login": "your-login"}, "search": {"pageInfo": {"hasNextPage": false}, "nodes": []}}}`),
			"the repo yourorg/backend is now neworg/server. Change it in the config file",
		},
		"a token of someone else": {
			answer(`{"data": {"repository": {"nameWithOwner": "yourorg/backend"}, "viewer": {"login": "ann"}, "search": {"pageInfo": {"hasNextPage": false}, "nodes": []}}}`),
			`the token from the top-level "github" block of the config file belongs to ann, but the username of the profile is your-login`,
		},
		"no viewer": {
			answer(`{"data": {"repository": {"nameWithOwner": "yourorg/backend"}, "viewer": null, "search": {"pageInfo": {"hasNextPage": false}, "nodes": []}}}`),
			"GitHub did not say who the token",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newMachine(t, todoConfig)
			m.http = tt.http
			got := m.run(t, "todo", "--json", "-p", "backend")
			if got.code != 1 || got.stdout != "" || !strings.Contains(got.stderr, tt.want) {
				t.Errorf("got %+v, want exit code 1, no stdout and %q", got, tt.want)
			}
		})
	}
}

func decode(t *testing.T, text string) any {
	t.Helper()
	var value any
	if err := json.Unmarshal([]byte(text), &value); err != nil {
		t.Fatalf("%q is not JSON: %v", text, err)
	}
	return value
}
