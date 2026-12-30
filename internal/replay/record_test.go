package replay_test

import (
	"encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/ek-hystax/porthole/internal/github"
	"github.com/ek-hystax/porthole/internal/replay"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

// server always gives the same answer, as a real one would.
func server(body string) roundTrip {
	return func(req *http.Request) (*http.Response, error) {
		header := http.Header{}
		header.Set("X-OAuth-Scopes", "repo, read:org")
		header.Set("X-GitHub-Request-Id", "real-request-id")
		header.Set("X-RateLimit-Remaining", "4999")
		header.Set("X-RateLimit-Reset", "946688400")
		return &http.Response{StatusCode: 200, Header: header, Request: req, Body: io.NopCloser(strings.NewReader(body))}, nil
	}
}

const realAnswer = `{
  "data": {
    "repository": {
      "nameWithOwner": "realorg/realrepo",
      "pr7": {
        "id": "PR_realid", "databaseId": 987654321, "number": 7, "isDraft": false, "state": "OPEN",
        "title": "Real title", "createdAt": "2026-12-01T09:00:00Z",
        "headRefOid": "0123456789abcdef0123456789abcdef01234567",
        "author": {"__typename": "User", "login": "real-author"},
        "somethingNew": "real words",
        "reviews": [
          {"author": {"login": "real-reviewer"}, "commit": {"oid": "0123456789abcdef0123456789abcdef01234567"}},
          {"author": {"login": "real-author"}, "commit": null}
        ]
      },
      "pr8": null
    }
  },
  "errors": [{"type": "NOT_FOUND", "path": ["repository", "pr8"], "message": "No real PR"}]
}`

const realRequest = `{
  "operationName": "Search",
  "query": "query Search {\n  search\n}",
  "variables": {"search": "repo:realorg/realrepo is:open", "owner": "realorg", "first": 5}
}`

// record sends one request through a Recorder and returns the saved file. The
// request carries fake-real-token.
func record(t *testing.T, answer, body string) (string, error) {
	t.Helper()
	recorder := replay.NewRecorder(server(answer), map[string]string{"realorg/realrepo": "yourorg/backend", "realorg": "yourorg"},
		"repo", "is", "open")
	req, err := http.NewRequestWithContext(t.Context(), "POST", "https://api.github.com/graphql", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer fake-real-token")
	resp, err := recorder.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	// The command that is recorded gets the real answer.
	if got, err := io.ReadAll(resp.Body); err != nil || string(got) != answer {
		t.Errorf("the command got %q, %v, want the answer unchanged", got, err)
	}
	dir := filepath.Join(t.TempDir(), "recording")
	if err := recorder.Save(dir); err != nil {
		if _, statErr := os.Stat(dir); statErr == nil {
			t.Error("Save failed and still wrote something")
		}
		return "", err
	}
	text, err := os.ReadFile(filepath.Join(dir, "01-Search.json"))
	if err != nil {
		t.Fatal(err)
	}
	return string(text), nil
}

func TestRecorderReplacesWhatIdentifiesPeopleAndProjects(t *testing.T) {
	t.Parallel()
	got, err := record(t, realAnswer, realRequest)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"real", "987654321", "0123456789abcdef"} {
		// The word is in the fixtures only as part of real values.
		if strings.Contains(strings.ToLower(got), text) {
			t.Errorf("the recording holds %q:\n%s", text, got)
		}
	}
	for _, text := range []string{
		`"search": "repo:yourorg/backend is:open"`, `"nameWithOwner": "yourorg/backend"`,
		`"state": "OPEN"`, `"__typename": "User"`, `"createdAt": "2026-12-01T09:00:00Z"`, `"number": 7`, `"isDraft": false`,
		`"type": "NOT_FOUND"`, `"pr8"`, `"title": "PR title 1"`, `"X-OAuth-Scopes": "repo, read:org"`,
	} {
		if !strings.Contains(got, text) {
			t.Errorf("the recording lacks %s:\n%s", text, got)
		}
	}
	// The path of an error names fields, which are not scrubbed.
	var saved struct {
		Response struct {
			Body struct {
				Errors []struct {
					Path []any `json:"path"`
				} `json:"errors"`
			} `json:"body"`
		} `json:"response"`
	}
	if err := json.Unmarshal([]byte(got), &saved); err != nil {
		t.Fatal(err)
	}
	if errs := saved.Response.Body.Errors; len(errs) != 1 || cmp.Diff([]any{"repository", "pr8"}, errs[0].Path) != "" {
		t.Errorf("errors = %+v, want one with the path repository, pr8", errs)
	}
	// The same person and the same commit keep one name.
	if n := strings.Count(got, `"user-1"`); n != 2 {
		t.Errorf("user-1 is there %d times, want 2 for the author:\n%s", n, got)
	}
	if n := strings.Count(got, `"0000000000000000000000000000000000000001"`); n != 2 {
		t.Errorf("the commit is there %d times, want 2:\n%s", n, got)
	}
}

// The program prints the link and the branch of a PR, so a recording has to have
// ones that look real.
func TestRecorderKeepsTheFormOfLinksAndBranches(t *testing.T) {
	t.Parallel()
	got, err := record(t, `{"data":{"search":[
		{"url":"https://github.com/realorg/realrepo/pull/7","headRefName":"real/branch"},
		{"url":"https://github.com/realorg/realrepo/pull/7#discussion_r987654321"},
		{"url":"https://github.com/another-real/project/pull/8","headRefName":"real/other"}
	]}}`, realRequest)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{
		`"url": "https://github.com/yourorg/backend/pull/7"`, `"headRefName": "branch-1"`, `"headRefName": "branch-2"`,
	} {
		if !strings.Contains(got, text) {
			t.Errorf("the recording lacks %s:\n%s", text, got)
		}
	}
	// A repo without a made-up name and a link to a comment say too much.
	for _, text := range []string{"real", "987654321"} {
		if strings.Contains(got, text) {
			t.Errorf("the recording holds %q:\n%s", text, got)
		}
	}
}

// A login seen in one answer is replaced in the next request, so that the
// recordings still fit together.
func TestRecorderKeepsLaterRequestsInStep(t *testing.T) {
	t.Parallel()
	recorder := replay.NewRecorder(server(`{"data": {"viewer": {"login": "real-login", "endCursor": "realcursor"}}}`), nil, "author")
	for _, body := range []string{
		`{"operationName": "Viewer", "query": "query Viewer { viewer }"}`,
		`{"operationName": "Next", "query": "query Next { next }", "variables": {"login": "real-login", "after": "realcursor", "search": "author:real-login"}}`,
	} {
		req, err := http.NewRequestWithContext(t.Context(), "POST", "https://api.github.com/graphql", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		resp, err := recorder.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	dir := t.TempDir()
	// Recordings of an earlier run must not stay beside the new ones.
	if err := os.WriteFile(filepath.Join(dir, "09-Old.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := recorder.Save(dir); err != nil {
		t.Fatal(err)
	}
	transport := replay.New(t, dir)
	_, err := send(t, transport, "POST", "https://api.github.com/graphql", `{"operationName": "Viewer", "query": "query Viewer { viewer }"}`)
	if err != nil {
		t.Error(err)
	}
	_, err = send(t, transport, "POST", "https://api.github.com/graphql",
		`{"operationName": "Next", "query": "query Next { next }", "variables": {"login": "user-1", "after": "text-1", "search": "author:user-1"}}`)
	if err != nil {
		t.Error(err)
	}
}

// The program searches for PRs that ask a team, with the name from an answer. A team
// often has a common word for a name, such as that of the made-up repo.
func TestRecorderKeepsRequestsForATeamInStep(t *testing.T) {
	t.Parallel()
	for name, names := range map[string]map[string]string{
		"the organization has a made-up name": {"real-org": "yourorg"},
		"the organization is not known":       nil,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			org := "yourorg"
			if names == nil {
				org = "user-1"
			}
			recorder := replay.NewRecorder(server(`{"data": {"team": {"combinedSlug": "real-org/backend"}, "asked": {"combinedSlug": "real-org/backend"}}}`), names, "review-requested", "repo", "yourorg", "backend")
			teams := `{"operationName": "Teams", "query": "query Teams { teams }"}`
			next := `{"operationName": "Next", "query": "query Next { next }", "variables": {"search": "review-requested:%s repo:yourorg/backend"}}`
			for _, body := range []string{teams, fmt.Sprintf(next, "real-org/backend")} {
				if _, err := send(t, recorder, "POST", "https://api.github.com/graphql", body); err != nil {
					t.Fatal(err)
				}
			}
			dir := t.TempDir()
			if err := recorder.Save(dir); err != nil {
				t.Fatal(err)
			}
			transport := replay.New(t, dir)
			answer, err := send(t, transport, "POST", "https://api.github.com/graphql", teams)
			if want := `"combinedSlug":"` + org + `/team-1"`; err != nil || strings.Count(strings.ReplaceAll(answer.body, " ", ""), want) != 2 {
				t.Errorf("got %s and %v, want %s twice", answer.body, err, want)
			}
			if _, err := send(t, transport, "POST", "https://api.github.com/graphql", fmt.Sprintf(next, org+"/team-1")); err != nil {
				t.Error(err)
			}
		})
	}
}

// The members of a team are asked for by its name alone. The name can be a word that
// the program itself writes in a request, such as "open".
func TestRecorderScrubsTheTeamWhoseMembersAreAskedFor(t *testing.T) {
	t.Parallel()
	const (
		teams   = `{"operationName": "Teams", "query": "query Teams { teams }"}`
		members = `{"operationName": "TeamMembers", "query": "query TeamMembers { members }", "variables": {"after": %s, "org": "%s", "team": "%s"}}`
	)
	names := map[string]string{"real-org": "yourorg"}
	answer := `{"data": {"team": {"combinedSlug": "real-org/open"}, "other": {"combinedSlug": "other-org/draft"}, "endCursor": "real-cursor"}}`

	recorder := replay.NewRecorder(server(answer), names, "open", "draft")
	for _, body := range []string{teams, fmt.Sprintf(members, "null", "real-org", "open"), fmt.Sprintf(members, `"real-cursor"`, "real-org", "open")} {
		if _, err := send(t, recorder, "POST", "https://api.github.com/graphql", body); err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	if err := recorder.Save(dir); err != nil {
		t.Fatal(err)
	}
	transport := replay.New(t, dir)
	for _, body := range []string{teams, fmt.Sprintf(members, "null", "yourorg", "team-2"), fmt.Sprintf(members, `"text-1"`, "yourorg", "team-2")} {
		if _, err := send(t, transport, "POST", "https://api.github.com/graphql", body); err != nil {
			t.Error(err)
		}
	}

	// A word that the program may use is still no team that an answer had.
	for _, team := range []string{"draft", "ops"} {
		recorder := replay.NewRecorder(server(answer), names, "open", "draft")
		for _, body := range []string{teams, fmt.Sprintf(members, "null", "real-org", team)} {
			if _, err := send(t, recorder, "POST", "https://api.github.com/graphql", body); err != nil {
				t.Fatal(err)
			}
		}
		if err := recorder.Save(t.TempDir()); err == nil || !strings.Contains(err.Error(), "a team that no answer has named") || strings.Contains(err.Error(), team) {
			t.Errorf("the team %s: got the error %v, want one that does not name it", team, err)
		}
	}
}

// A cursor in a list of files is an encoded number. The program makes the next ones
// itself, before an answer has them.
func TestRecorderKeepsTheCursorsOfFiles(t *testing.T) {
	t.Parallel()
	const (
		first = `{"operationName": "First", "query": "query First { files }"}`
		next  = `{"operationName": "Next", "query": "query Next { files }", "variables": {"after": "%s"}}`
	)
	recorder := replay.NewRecorder(server(`{"data": {"files": {"endCursor": "MTAw"}, "title": "MTAw"}}`), nil)
	for _, body := range []string{first, fmt.Sprintf(next, "MjAw")} {
		if _, err := send(t, recorder, "POST", "https://api.github.com/graphql", body); err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	if err := recorder.Save(dir); err != nil {
		t.Fatal(err)
	}
	transport := replay.New(t, dir)
	answer, err := send(t, transport, "POST", "https://api.github.com/graphql", first)
	if text := strings.ReplaceAll(answer.body, " ", ""); err != nil || !strings.Contains(text, `"endCursor":"MTAw"`) || strings.Contains(text, `"title":"MTAw"`) {
		t.Errorf("got %s and %v, want the cursor and another title", answer.body, err)
	}
	if _, err := send(t, transport, "POST", "https://api.github.com/graphql", fmt.Sprintf(next, "MjAw")); err != nil {
		t.Error(err)
	}

	// Any other word may be real, also one that is an encoded number by chance.
	for _, text := range []string{"secret", "MTA", "MTAx", "author:MTAw"} {
		recorder = replay.NewRecorder(server(`{}`), nil, "author")
		if _, err := send(t, recorder, "POST", "https://api.github.com/graphql", fmt.Sprintf(next, text)); err != nil {
			t.Fatal(err)
		}
		if err := recorder.Save(t.TempDir()); err == nil {
			t.Errorf("%q was saved", text)
		}
	}
}

func TestRecorderSavesNothingWhenARealValueIsLeft(t *testing.T) {
	t.Parallel()
	inQuery := func(text string) string { return strings.Replace(realRequest, "search\\n}", text+"\\n}", 1) }
	tests := map[string]struct{ answer, request, want string }{
		"the token in the query":     {realAnswer, inQuery("fake-real-token"), "the token of the request"},
		"a token of a known form":    {realAnswer, inQuery("ghp_0123456789abcdefABCDEF"), "a token is in it"},
		"a login seen in the answer": {realAnswer, inQuery("real-reviewer"), `the real value "real-reviewer" is in it`},
		"a name in other letters":    {realAnswer, inQuery("RealOrg"), `the real value "realorg" is in it`},
		"a name as a key":            {`{"data": {"realorg": 1}}`, realRequest, `the real value "realorg" is in it`},
		"a body that is not JSON":    {`<html>`, realRequest, "the answer to Search is not JSON"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := record(t, tt.answer, tt.request)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want it to contain %q", err, tt.want)
			}
			if strings.Contains(err.Error(), "fake-real-token") || strings.Contains(err.Error(), "ghp_") {
				t.Errorf("the error holds a token: %v", err)
			}
		})
	}
}

// exchange is a request and the real answer to it.
type exchange struct{ method, url, body, answer string }

// programWords are the words that the requests of these tests have besides
// names.
var programWords = []string{"user", "orgs", "teams", "members", "search", "issues", "author", "repo", "is", "open", "in", "title", "head"}

func recordAll(t *testing.T, names map[string]string, exchanges ...exchange) (string, error) {
	t.Helper()
	answer := ""
	recorder := replay.NewRecorder(roundTrip(func(req *http.Request) (*http.Response, error) {
		return server(answer)(req)
	}), names, programWords...)
	for _, e := range exchanges {
		answer = e.answer
		if _, err := send(t, recorder, e.method, e.url, e.body); err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	return dir, recorder.Save(dir)
}

func searchFor(text, answer string) exchange {
	return exchange{
		"POST", "https://api.github.com/graphql",
		`{"operationName": "Search", "query": "query Search { search }", "variables": {"search": "` + text + `"}}`, answer,
	}
}

// A body such as that of a request to Jira holds ticket keys, which nothing replaces.
func TestRecorderRefusesABodyThatIsNoQuery(t *testing.T) {
	t.Parallel()
	_, err := record(t, `{"issues": []}`, `{"issueIdsOrKeys": ["REAL-1"]}`)
	if err == nil || !strings.Contains(err.Error(), "only GraphQL queries can be recorded") {
		t.Errorf("err = %v, want a refusal", err)
	}
}

func TestRecorderReplacesNamesInAnEncodedURL(t *testing.T) {
	t.Parallel()
	const api = "https://api.github.com"
	dir, err := recordAll(t, map[string]string{"realorg/realrepo": "yourorg/backend", "realorg": "yourorg"},
		exchange{"GET", api + "/user", "", `{"login": "real-login"}`},
		exchange{"GET", api + "/orgs/realorg/teams", "", `[{"slug": "real-team"}]`},
		exchange{"GET", api + "/search/issues?q=author%3Areal-login+repo%3Arealorg%2Frealrepo&page=1", "", `{}`},
		exchange{"GET", api + "/orgs/realorg/teams/real-team/members", "", `[]`},
	)
	if err != nil {
		t.Fatal(err)
	}
	transport := replay.New(t, dir)
	for _, url := range []string{
		"/user", "/orgs/yourorg/teams", "/orgs/yourorg/teams/text-1/members",
		// The order and the encoding of the parameters do not matter.
		"/search/issues?page=1&q=author:user-1%20repo:yourorg/backend",
	} {
		if _, err := send(t, transport, "GET", api+url, ""); err != nil {
			t.Error(err)
		}
	}
}

func TestRecorderRefusesARequestThatHoldsAValueOfAnAnswer(t *testing.T) {
	t.Parallel()
	const answer = `{"data": {"title": "Real title", "headRefName": "secret-branch"}}`
	tests := map[string][]exchange{
		"a title seen before":      {searchFor("is:open", answer), searchFor("Real title in:title", answer)},
		"a branch seen before":     {searchFor("is:open", answer), searchFor("head:secret-branch", answer)},
		"a branch seen only later": {searchFor("secret-branch", `{"data": {}}`), searchFor("is:open", answer)},
		"a branch in a URL": {
			searchFor("is:open", answer),
			{"GET", "https://api.github.com/search?q=head%3Asecret-branch", "", `{}`},
		},
	}
	for name, exchanges := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if _, err := recordAll(t, nil, exchanges...); err == nil {
				t.Error("got no error")
			}
		})
	}
	// A common word can be the title of something. The caller then says so.
	if _, err := recordAll(t, map[string]string{"open": "open"}, searchFor("is:open", `{"data": {"title": "open"}}`)); err != nil {
		t.Errorf("err = %v for a word that the caller allows", err)
	}
}

// No answer repeats these values, so only their words can give them away.
func TestRecorderRefusesARequestWithAWordNobodyVouchedFor(t *testing.T) {
	t.Parallel()
	const (
		api     = "https://api.github.com"
		nothing = `{"data": {"search": {"nodes": []}}}`
	)
	names := map[string]string{"realorg": "yourorg"}
	tests := map[string]struct {
		exchange exchange
		want     string
	}{
		"a login in a search without results":    {searchFor("author:jane-real is:open", nothing), `"jane-real"`},
		"a title in a search without results":    {searchFor(`in:title \"Fix the acquisition\"`, nothing), `"Fix"`},
		"a name that is longer than a known one": {searchFor("repo:realorg-private", nothing), `"realorg-private"`},
		"an organization in a path":              {exchange{"GET", api + "/orgs/otherorg/teams", "", `[]`}, `"otherorg"`},
		"a login in a URL parameter":             {exchange{"GET", api + "/search/issues?q=author%3Ajane-real", "", `{}`}, `"jane-real"`},
		"a login inside a variable":              {exchange{"POST", api + "/graphql", `{"operationName": "Q", "query": "query Q { q }", "variables": {"filter": {"logins": ["jane-real"]}}}`, `{}`}, `"jane-real"`},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir, err := recordAll(t, names, tt.exchange)
			if err == nil || !strings.Contains(err.Error(), "the request holds "+tt.want) {
				t.Errorf("err = %v, want it to name %s", err, tt.want)
			}
			if files, _ := filepath.Glob(filepath.Join(dir, "*")); len(files) != 0 {
				t.Errorf("Save failed and still wrote %q", files)
			}
		})
	}
	// With a name for the login it is saved, and so is a request of numbers and
	// program words only.
	dir, err := recordAll(t, map[string]string{"realorg": "yourorg", "jane-real": "your-login"},
		searchFor("author:jane-real is:open", nothing),
		exchange{"GET", api + "/search/issues?q=repo%3Arealorg+is%3Aopen&page=2&since=2026-12-01T09%3A00%3A00Z", "", `{}`})
	if err != nil {
		t.Fatal(err)
	}
	text, err := os.ReadFile(filepath.Join(dir, "01-Search.json"))
	if err != nil || !strings.Contains(string(text), "author:your-login is:open") {
		t.Errorf("the recording is %s, %v, want the search with the made-up login", text, err)
	}
}

// Go ranges over a map in another order every time, and the made-up values are
// numbered as they come.
func TestRecordingsAreTheSameEveryTime(t *testing.T) {
	t.Parallel()
	const user = `{"login": "real-login", "name": "real-login", "bio": "b1", "company": "c1", "blog": "d1",
		"id": 987654321, "owner_id": 987654322}`
	first := ""
	for range 30 {
		dir, err := recordAll(t, nil, exchange{"GET", "https://api.github.com/user", "", user})
		if err != nil {
			t.Fatal(err)
		}
		text, err := os.ReadFile(filepath.Join(dir, "01-GET.json"))
		if err != nil {
			t.Fatal(err)
		}
		if first == "" {
			first = string(text)
		}
		if string(text) != first {
			t.Fatalf("two recordings of one answer differ:\n%s\n%s", first, text)
		}
	}
	if !strings.Contains(first, `"login": "user-1"`) {
		t.Errorf("the login is not user-1:\n%s", first)
	}
	// REST gives IDs as numbers, under names of its own.
	for _, id := range []string{"987654321", "987654322"} {
		if strings.Contains(first, id) {
			t.Errorf("the recording holds the ID %s:\n%s", id, first)
		}
	}
}

// A test that replays a rate limit must see what the recorded run saw.
func TestARecordedRateLimitReplaysAsOne(t *testing.T) {
	t.Parallel()
	const (
		secondary = `{"message": "You have exceeded a secondary rate limit. Please wait a few minutes before you try again.",
			"documentation_url": "https://docs.github.com/real-page"}`
		primary = `{"message": "API rate limit exceeded for user ID 987654321.", "documentation_url": "https://docs.github.com/real-page"}`
		inQuery = `{"errors": [{"type": "RATE_LIMITED", "message": "API rate limit exceeded for user ID 987654321."}]}`
	)
	now := func() time.Time { return time.Unix(946684800, 0) }
	reached := []string{"X-RateLimit-Remaining", "0", "X-RateLimit-Reset", "946685400"} // ten minutes later
	tests := map[string]struct {
		status  int
		body    string
		headers []string
		want    string
	}{
		"403 with nothing remaining":                  {403, primary, reached, "Try again in 10m0s"},
		"403 with nothing remaining, no message":      {403, `{}`, reached, "Try again in 10m0s"},
		"429 with nothing remaining":                  {429, primary, reached, "Try again in 10m0s"},
		"200 with a GraphQL error":                    {200, inQuery, reached, "Try again in 10m0s"},
		"403 that only says so":                       {403, secondary, nil, "Try again in 1m0s"},
		"403 that only says so, of the primary limit": {403, primary, nil, "Try again in 1m0s"},
		"200 with an error that only says so": {
			200, `{"errors": [{"message": "API rate limit exceeded for user ID 987654321."}]}`, nil, "Try again in 1m0s",
		},
		"200 that only says so": {200, secondary, nil, "Try again in 1m0s"},
		"200 with retry-after":  {200, secondary, []string{"Retry-After", "30"}, "Try again in 30s"},
		"403 with retry-after":  {403, secondary, []string{"Retry-After", "30"}, "Try again in 30s"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			recorder := replay.NewRecorder(roundTrip(func(req *http.Request) (*http.Response, error) {
				header := http.Header{}
				for i := 0; i < len(tt.headers); i += 2 {
					header.Set(tt.headers[i], tt.headers[i+1])
				}
				return &http.Response{StatusCode: tt.status, Header: header, Request: req, Body: io.NopCloser(strings.NewReader(tt.body))}, nil
			}), nil)
			viewer := func(transport http.RoundTripper) string {
				client := github.New(github.Options{Transport: transport, Now: now, Token: "fake-real-token", TokenName: "the token"})
				_, err := client.Viewer(t.Context())
				if err == nil {
					t.Fatal("got no error")
				}
				return err.Error()
			}
			live := viewer(recorder)
			if !strings.Contains(live, "GitHub's rate limit is reached. "+tt.want) {
				t.Fatalf("the live error is %q, want a rate limit and %q", live, tt.want)
			}
			dir := t.TempDir()
			if err := recorder.Save(dir); err != nil {
				t.Fatal(err)
			}
			if replayed := viewer(replay.New(t, dir)); replayed != live {
				t.Errorf("the replayed error is %q, want %q as it was live", replayed, live)
			}
			text, err := os.ReadFile(filepath.Join(dir, "01-Viewer.json"))
			if err != nil {
				t.Fatal(err)
			}
			for _, real := range []string{"987654321", "real-page"} {
				if strings.Contains(string(text), real) {
					t.Errorf("the recording holds %q:\n%s", real, text)
				}
			}
		})
	}
	// Without a limit the two headers would only make every recording differ.
	got, err := record(t, realAnswer, realRequest)
	if err != nil || strings.Contains(got, "X-RateLimit") {
		t.Errorf("a recording without a limit holds rate limit headers, or failed with %v:\n%s", err, got)
	}
}
