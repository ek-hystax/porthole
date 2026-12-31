package github_test

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/ek-hystax/porthole/internal/github"
)

const token = "fake-secret-token"

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

// reply always gives the same answer. headers is "Name: value" lines.
func reply(status int, body string, headers ...string) roundTrip {
	return func(req *http.Request) (*http.Response, error) {
		header := http.Header{}
		for _, line := range headers {
			name, value, _ := strings.Cut(line, ": ")
			header.Add(name, value)
		}
		return &http.Response{StatusCode: status, Header: header, Request: req, Body: io.NopCloser(strings.NewReader(body))}, nil
	}
}

func newClient(transport http.RoundTripper) *github.Client {
	return github.New(github.Options{Transport: transport, Now: time.Now, Token: token, TokenName: "the test token"})
}

func TestGraphQLSendsANamedQueryWithTheToken(t *testing.T) {
	t.Parallel()
	client := newClient(roundTrip(func(req *http.Request) (*http.Response, error) {
		if got, want := req.Method+" "+req.URL.String(), "POST https://api.github.com/graphql"; got != want {
			t.Errorf("request = %q, want %q", got, want)
		}
		if got, want := req.Header.Get("Authorization"), "Bearer "+token; got != want {
			t.Errorf("Authorization = %q, want %q", got, want)
		}
		var got any
		if err := json.UnmarshalRead(req.Body, &got); err != nil {
			t.Error(err)
		}
		want := map[string]any{
			"operationName": "PullRequest",
			"query":         "query PullRequest($number: Int!) { number }",
			"variables":     map[string]any{"number": 12.0},
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("body (-want +got):\n%s", diff)
		}
		return reply(200, `{"data": {"number": 12}}`)(req)
	}))
	var data struct {
		Number int `json:"number"`
	}
	partial, err := client.GraphQL(t.Context(), "query PullRequest($number: Int!) { number }", map[string]any{"number": 12}, &data)
	if err != nil || partial != nil || data.Number != 12 {
		t.Errorf("got %+v, %v, %v, want 12 and no errors", data, partial, err)
	}
}

func TestGraphQLRefusesAQueryWithoutAName(t *testing.T) {
	t.Parallel()
	var data any
	if _, err := newClient(reply(200, `{"data": {}}`)).GraphQL(t.Context(), "{ viewer { login } }", nil, &data); err == nil {
		t.Error("got no error")
	}
}

func TestGraphQLReturnsTheDataAndTheErrors(t *testing.T) {
	t.Parallel()
	// The shape comes from a real response for one PR that exists and one that
	// does not.
	client := newClient(reply(200, `{
		"data": {"repository": {"pr1": {"number": 1}, "pr2": null}},
		"errors": [{"type": "NOT_FOUND", "path": ["repository", "pr2"], "locations": [{"line": 1, "column": 85}],
			"message": "Could not resolve to a PullRequest with the number of 2."}]
	}`))
	type pr struct {
		Number int `json:"number"`
	}
	var data struct {
		Repository map[string]*pr `json:"repository"`
	}
	partial, err := client.GraphQL(t.Context(), "query PRs { repository }", nil, &data)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(map[string]*pr{"pr1": {1}, "pr2": nil}, data.Repository); diff != "" {
		t.Errorf("data (-want +got):\n%s", diff)
	}
	want := github.QueryErrors{{
		Type: "NOT_FOUND", Path: []any{"repository", "pr2"}, Message: "Could not resolve to a PullRequest with the number of 2.",
	}}
	if diff := cmp.Diff(want, partial); diff != "" {
		t.Errorf("errors (-want +got):\n%s", diff)
	}
}

func TestFailedCalls(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		answer roundTrip
		want   string
	}{
		"errors without data": {
			reply(200, `{"errors": [{"message": "Field 'nope' doesn't exist on type 'Query'"}]}`), "Field 'nope' doesn't exist",
		},
		"errors with null data": {
			reply(200, `{"data": null, "errors": [{"message": "Something went wrong"}]}`), "Something went wrong",
		},
		"neither data nor errors": {reply(200, `{}`), "without data"},
		"not JSON":                {reply(200, `<html>`), "not valid JSON"},
		"a rejected token":        {reply(401, `{"message": "Bad credentials"}`), "GitHub rejected the test token"},
		"a status with a message": {
			reply(403, `{"message": "Resource protected by organization SAML enforcement."}`, "X-OAuth-Scopes: repo, read:org"),
			"403 Forbidden: Resource protected by organization SAML enforcement.",
		},
		"a status without JSON": {reply(502, `<html>`), "502 Bad Gateway"},
		"no connection": {
			func(*http.Request) (*http.Response, error) { return nil, errors.New("no route to host") }, "no route to host",
		},
		"a dropped connection": {
			func(req *http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: 200, Request: req, Body: io.NopCloser(brokenReader{})}, nil
			}, "connection reset",
		},
		"a missing scope": {
			reply(200, `{"data": {}}`, "X-OAuth-Scopes: gist, repo"), "the test token lacks the scope read:org",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var data any
			partial, err := newClient(tt.answer).GraphQL(t.Context(), "query Q { q }", nil, &data)
			if err == nil || partial != nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("got %v and %v, want an error with %q", partial, err, tt.want)
			}
		})
	}
}

// A rate limit on one part of a query does not take away the other parts.
func TestGraphQLReturnsTheDataBesideARateLimit(t *testing.T) {
	t.Parallel()
	requests := 0
	client := newClient(roundTrip(func(req *http.Request) (*http.Response, error) {
		requests++
		return reply(200, `{
			"data": {"a": {"name": "good"}, "b": null},
			"errors": [{"type": "RATE_LIMITED", "path": ["b"], "message": "API rate limit exceeded for user ID 1."}]
		}`, "Retry-After: 30")(req)
	}))
	var data struct {
		A *struct {
			Name string `json:"name"`
		} `json:"a"`
	}
	partial, err := client.GraphQL(t.Context(), "query Q { a b }", nil, &data)
	if err != nil || data.A == nil || data.A.Name != "good" {
		t.Fatalf("got %+v, %v, want the data of a", data.A, err)
	}
	if len(partial) != 1 || partial[0].Type != "RATE_LIMITED" {
		t.Errorf("errors = %+v, want the rate limit", partial)
	}
	// The limit still holds for the next call.
	_, err = client.GraphQL(t.Context(), "query Q { a b }", nil, &data)
	if err == nil || !strings.Contains(err.Error(), "GitHub's rate limit is reached. Try again in 30s") || requests != 1 {
		t.Errorf("the next call: err = %v after %d requests, want a rate limit and no second request", err, requests)
	}
}

type brokenReader struct{}

func (brokenReader) Read([]byte) (int, error) { return 0, errors.New("connection reset") }

func TestScopes(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		token   string
		headers []string
		ok      bool
	}{
		"both":                               {token, []string{"X-OAuth-Scopes: repo, read:org"}, true},
		"admin:org includes read:org":        {token, []string{"X-OAuth-Scopes: repo, admin:org"}, true},
		"write:org includes read:org":        {token, []string{"X-OAuth-Scopes: write:org, repo"}, true},
		"public_repo is not repo":            {token, []string{"X-OAuth-Scopes: public_repo, read:org"}, false},
		"a fine-grained token has no scopes": {token, nil, true},
		"an empty list says nothing":         {token, []string{"X-OAuth-Scopes: "}, true},
		// Only a classic token has scopes, and this is one with none ticked.
		"an empty list for a classic token": {"ghp_" + token, []string{"X-OAuth-Scopes: "}, false},
		// gh has such a token.
		"an empty list for an OAuth token": {"gho_" + token, []string{"X-OAuth-Scopes: "}, false},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			client := github.New(github.Options{Transport: reply(200, `{}`, tt.headers...), Now: time.Now, Token: tt.token, TokenName: "the token"})
			var data any
			if err := client.REST(t.Context(), "/user", &data); (err == nil) != tt.ok {
				t.Errorf("err = %v, want success: %t", err, tt.ok)
			}
		})
	}
}

func TestREST(t *testing.T) {
	t.Parallel()
	client := newClient(roundTrip(func(req *http.Request) (*http.Response, error) {
		if got, want := req.Method+" "+req.URL.String(), "GET https://api.github.com/user/teams?per_page=100"; got != want {
			t.Errorf("request = %q, want %q", got, want)
		}
		if got, want := req.Header.Get("Authorization"), "Bearer "+token; got != want {
			t.Errorf("Authorization = %q, want %q", got, want)
		}
		return reply(200, `[{"slug": "backend"}]`)(req)
	}))
	var teams []struct {
		Slug string `json:"slug"`
	}
	if err := client.REST(t.Context(), "/user/teams?per_page=100", &teams); err != nil || len(teams) != 1 || teams[0].Slug != "backend" {
		t.Errorf("got %+v, %v, want one team", teams, err)
	}
	if err := newClient(reply(404, `{"message": "Not Found"}`)).REST(t.Context(), "/nope", &teams); err == nil || !strings.Contains(err.Error(), "404 Not Found") {
		t.Errorf("err = %v, want a 404", err)
	}
}

// A path that does not start with a slash could name another host, such as
// api.github.com@evil.example.
func TestRESTSendsTheTokenOnlyToGitHub(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"@evil.example/x", ".evil.example/x", "user", "https://api.github.com/user"} {
		client := newClient(roundTrip(func(req *http.Request) (*http.Response, error) {
			t.Errorf("%q: a request went to %s", path, req.URL.Host)
			return reply(200, `{}`)(req)
		}))
		var data any
		if err := client.REST(t.Context(), path, &data); err == nil || !strings.Contains(err.Error(), "must start with a slash") {
			t.Errorf("%q: err = %v, want a refusal", path, err)
		}
	}
	// Two slashes do not change the host either.
	client := newClient(roundTrip(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "api.github.com" {
			t.Errorf("a request went to %s", req.URL.Host)
		}
		return reply(200, `{}`)(req)
	}))
	var data any
	if err := client.REST(t.Context(), "//evil.example/x", &data); err != nil {
		t.Error(err)
	}
}

func TestAMissingScopeSaysHowToAddIt(t *testing.T) {
	t.Parallel()
	client := github.New(github.Options{
		Transport: reply(200, `{}`, "X-OAuth-Scopes: repo"), Now: time.Now, Token: token, TokenName: "the token", ScopeFix: "Ask for it",
	})
	var data any
	err := client.REST(t.Context(), "/user", &data)
	if want := "the token lacks the scope read:org. Porthole needs repo and read:org. Ask for it"; err == nil || err.Error() != want {
		t.Errorf("err = %v, want %q", err, want)
	}
}

// In a synctest bubble the clock moves only when the test sleeps. It starts at
// 2000-01-01 00:00:00 UTC, which is 946684800.
func TestPauses(t *testing.T) {
	t.Parallel()
	const secondary = `{"message": "You have exceeded a secondary rate limit. Please wait a few minutes before you try again."}`
	tests := map[string]struct {
		answer roundTrip
		wait   time.Duration
	}{
		"an outage with retry-after": {reply(503, `<html>`, "Retry-After: 30"), 30 * time.Second},
		"429 with retry-after":       {reply(429, `{}`, "Retry-After: 30"), 30 * time.Second},
		"403 with retry-after":       {reply(403, `{}`, "Retry-After: 30"), 30 * time.Second},
		"retry-after beats the reset time": {
			reply(403, `{}`, "Retry-After: 30", "X-RateLimit-Remaining: 0", "X-RateLimit-Reset: 946685400"), 30 * time.Second,
		},
		"403 with nothing remaining": {
			reply(403, `{}`, "X-RateLimit-Remaining: 0", "X-RateLimit-Reset: 946685400"), 10 * time.Minute,
		},
		"403 that only says so": {reply(403, secondary), time.Minute},
		"200 with a GraphQL error": {
			reply(200, `{"errors": [{"type": "RATE_LIMITED", "message": "API rate limit exceeded for user ID 1."}]}`,
				"X-RateLimit-Remaining: 0", "X-RateLimit-Reset: 946685400"), 10 * time.Minute,
		},
		"200 with the other error type": {reply(200, `{"errors": [{"type": "RATE_LIMIT", "message": "no"}]}`), time.Minute},
		"200 with only the error type":  {reply(200, `{"errors": [{"type": "RATE_LIMITED", "message": "slow down"}]}`), time.Minute},
		// RFC 9110 allows a date. GitHub documents seconds only.
		"an outage with retry-after as a date":         {reply(503, `<html>`, "Retry-After: Sat, 01 Jan 2000 00:10:00 GMT"), 10 * time.Minute},
		"an outage with a retry-after that is neither": {reply(503, `<html>`, "Retry-After: soon"), time.Minute},
		// The clocks may differ, and a wait of nothing or less is no wait.
		"a reset time that has passed": {
			reply(403, `{}`, "X-RateLimit-Remaining: 0", "X-RateLimit-Reset: 946684680"), time.Second,
		},
		"a retry-after of nothing":   {reply(429, `{}`, "Retry-After: 0"), time.Second},
		"200 with a secondary limit": {reply(200, secondary, "Retry-After: 30"), 30 * time.Second},
		"200 with a secondary limit in the errors": {
			reply(200, `{"data": null, "errors": [`+secondary+`]}`, "Retry-After: 30"), 30 * time.Second,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				requests := 0
				client := newClient(roundTrip(func(req *http.Request) (*http.Response, error) {
					requests++
					if requests == 1 {
						return tt.answer(req)
					}
					return reply(200, `{"data": {}}`)(req)
				}))
				call := func() error {
					var data any
					_, err := client.GraphQL(t.Context(), "query Q { q }", nil, &data)
					return err
				}
				want := "GitHub's rate limit is reached. Try again in " + tt.wait.String()
				if strings.HasPrefix(name, "an outage") {
					want = "GitHub is not available. Try again in " + tt.wait.String()
				}
				if err := call(); err == nil || !strings.Contains(err.Error(), want) {
					t.Errorf("err = %v, want it to contain %q", err, want)
				}
				if got := client.Wait(); got != tt.wait {
					t.Errorf("Wait() = %s, want %s", got, tt.wait)
				}
				time.Sleep(tt.wait - time.Second)
				if err := call(); err == nil || !strings.Contains(err.Error(), "Try again in 1s") || requests != 1 {
					t.Errorf("before the wait is over: err = %v after %d requests, want an error and no second request", err, requests)
				}
				time.Sleep(time.Second)
				if got := client.Wait(); got != 0 {
					t.Errorf("after the wait: Wait() = %s, want 0", got)
				}
				if err := call(); err != nil || requests != 2 {
					t.Errorf("after the wait: err = %v after %d requests, want success", err, requests)
				}
			})
		})
	}
}

// Two calls can be on their way at once. The one that comes back last must not
// shorten the wait that the other was told.
func TestALaterAnswerDoesNotShortenThePause(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		retryAfter := make(chan string)
		client := newClient(roundTrip(func(req *http.Request) (*http.Response, error) {
			return reply(429, `{}`, "Retry-After: "+<-retryAfter)(req)
		}))
		errs := make(chan error)
		call := func() {
			var data any
			errs <- client.REST(t.Context(), "/x", &data)
		}
		go call()
		go call()
		synctest.Wait() // both have a request on its way
		retryAfter <- "600"
		first := <-errs
		retryAfter <- "5"
		for _, err := range []error{first, <-errs, client.REST(t.Context(), "/x", new(any))} {
			if err == nil || !strings.Contains(err.Error(), "Try again in 10m0s") {
				t.Errorf("err = %v, want the longer wait of 10m0s", err)
			}
		}
	})
}

// A wait that is told too short makes the user try again too early.
func TestTheWaitIsRoundedUp(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		client := newClient(reply(429, `{}`, "Retry-After: 30"))
		call := func() error {
			var data any
			return client.REST(t.Context(), "/x", &data)
		}
		if err := call(); err == nil {
			t.Fatal("got no error")
		}
		time.Sleep(400 * time.Millisecond)
		if err := call(); err == nil || !strings.Contains(err.Error(), "Try again in 30s") {
			t.Errorf("err = %v with 29.6 seconds left, want 30s", err)
		}
	})
}

// A REST body can hold any text, such as a commit message.
func TestRESTDataThatMentionsARateLimit(t *testing.T) {
	t.Parallel()
	var data any
	if err := newClient(reply(200, `{"message": "Fix the API rate limit"}`)).REST(t.Context(), "/commit", &data); err != nil {
		t.Error(err)
	}
}

func TestACallTimesOut(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		client := newClient(roundTrip(func(req *http.Request) (*http.Response, error) {
			<-req.Context().Done()
			return nil, req.Context().Err()
		}))
		start := time.Now()
		_, err := client.Viewer(t.Context())
		if err == nil || !strings.Contains(err.Error(), "GitHub did not answer in time") {
			t.Errorf("err = %v, want a timeout", err)
		}
		if got := time.Since(start); got != 30*time.Second {
			t.Errorf("gave up after %s, want 30s", got)
		}
	})
}

func TestViewer(t *testing.T) {
	t.Parallel()
	login, err := newClient(reply(200, `{"data": {"viewer": {"login": "your-login"}}}`)).Viewer(t.Context())
	if err != nil || login != "your-login" {
		t.Errorf("got %q, %v, want your-login", login, err)
	}
	if _, err := newClient(reply(200, `{"data": {"viewer": null}, "errors": [{"message": "no viewer"}]}`)).Viewer(t.Context()); err == nil {
		t.Error("got no error for a response without a login")
	}
}

// A server or a proxy could repeat the request in its answer.
func TestTheTokenStaysOutOfErrorsAndLogs(t *testing.T) {
	t.Parallel()
	answers := map[string]roundTrip{
		"status":        reply(400, `{"message": "bad header: Bearer `+token+`"}`),
		"GraphQL error": reply(200, `{"errors": [{"message": "`+token+`"}]}`),
		"not JSON":      reply(200, token),
		"transport": func(req *http.Request) (*http.Response, error) {
			return nil, fmt.Errorf("proxy refused %s", req.Header.Get("Authorization"))
		},
	}
	for name, answer := range answers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			client := newClient(answer)
			_, err := client.Viewer(t.Context())
			if err == nil {
				t.Fatal("got no error")
			}
			var log strings.Builder
			slog.New(slog.NewTextHandler(&log, nil)).Error("failed", "err", err, "client", client)
			if text := fmt.Sprintf("%v %+v %#v %+v %#v %s", err, err, err, client, client, &log); strings.Contains(text, token) {
				t.Errorf("the token is in %q", text)
			}
		})
	}
	var created struct {
		At time.Time `json:"at"`
	}
	if err := newClient(reply(200, `{"at": "`+token+`"}`)).REST(t.Context(), "/x", &created); err == nil || strings.Contains(err.Error(), token) {
		t.Errorf("err = %v, want one without the token", err)
	}
	var data any
	partial, err := newClient(reply(200, `{"data": {}, "errors": [{"message": "`+token+`"}]}`)).GraphQL(t.Context(), "query Q { q }", nil, &data)
	if err != nil || strings.Contains(partial.Error(), token) {
		t.Errorf("partial errors = %v, %v, want them without the token", partial, err)
	}
}
