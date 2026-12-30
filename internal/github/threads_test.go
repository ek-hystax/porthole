package github_test

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/ek-hystax/porthole/internal/github"
	"github.com/ek-hystax/porthole/internal/review"
)

// pagesAsked gives each answer once, in turn, and notes which pages each request
// asks for, such as "t1: 1 reviewThreads 100 after abc". An answer of null is a
// request that fails.
type pagesAsked struct {
	t        *testing.T
	answers  []jsontext.Value
	requests [][]string
}

var pagePattern = regexp.MustCompile(`(\w+): pullRequest\(number: (\d+)\)|(reviewThreads|files)\(first: (\d+)(?:, after: \$(\w+))?\)`)

func (p *pagesAsked) RoundTrip(req *http.Request) (*http.Response, error) {
	defer req.Body.Close()
	var body struct {
		Query     string            `json:"query"`
		Variables map[string]string `json:"variables"`
	}
	if err := json.UnmarshalRead(req.Body, &body); err != nil {
		p.t.Error(err)
	}
	if body.Variables["owner"] != "yourorg" || body.Variables["name"] != "backend" {
		p.t.Errorf("variables = %v, want the repo yourorg/backend", body.Variables)
	}
	var pages []string
	for _, m := range pagePattern.FindAllStringSubmatch(body.Query, -1) {
		if m[1] != "" {
			pages = append(pages, m[1]+": "+m[2])
			continue
		}
		pages[len(pages)-1] += " " + m[3] + " " + m[4]
		if m[5] != "" {
			pages[len(pages)-1] += " after " + body.Variables[m[5]]
		}
	}
	p.requests = append(p.requests, pages)
	if len(p.requests) > len(p.answers) {
		// An error would not do: a client that asks again would go on for ever.
		p.t.Fatal("there was one request too many")
	}
	answer := p.answers[len(p.requests)-1]
	if answer.Kind() == 'n' {
		return reply(http.StatusBadGateway, "<html>")(req)
	}
	return reply(http.StatusOK, string(answer))(req)
}

type legacyCount struct {
	Total    int `json:"total"`
	Pending  int `json:"pending"`
	Answered int `json:"answered"`
	Resolved int `json:"resolved"`
}

func newLegacyCount(c review.ThreadCount) legacyCount {
	return legacyCount{c.Total(), c.Pending, c.Answered, c.Resolved}
}

type legacyThreads struct {
	Mine      legacyCount            `json:"mine"`
	Unwatched legacyCount            `json:"unwatched"`
	Watched   map[string]legacyCount `json:"watched"` // by the login in lower case
	Truncated bool                   `json:"truncated"`
}

type legacyFiles struct {
	Viewed    int  `json:"viewed"`
	Total     int  `json:"total"`
	Truncated bool `json:"truncated"`
}

type legacyResult struct {
	Name  string `json:"name"`
	State struct {
		Threads map[string]legacyThreads `json:"threads"` // by the number of the PR
		Viewed  map[string]legacyFiles   `json:"viewed"`
	} `json:"state"`
	Requests [][]string `json:"requests"`
}

// TestThreadsAndFilesMatchGhPrTools gives both tools the same answers of GitHub.
// Both have to ask for the same pages and count the same. testdata/legacy/SOURCE
// says where the results of gh-pr-tools come from.
func TestThreadsAndFilesMatchGhPrTools(t *testing.T) {
	t.Parallel()
	type account struct {
		Login string `json:"login"`
	}
	var cases []struct {
		Name  string `json:"name"`
		Files bool   `json:"files"`
		// gh-pr-tools drops the error, so this is not in its results.
		Fails bool   `json:"fails"`
		Watch string `json:"watch"`
		PRs   []struct {
			Number    int       `json:"number"`
			Author    account   `json:"author"`
			Assignees []account `json:"assignees"`
		} `json:"prs"`
		Answers []jsontext.Value `json:"answers"`
	}
	readLegacy(t, "threads.cases.json", &cases)
	var want []legacyResult
	readLegacy(t, "threads.want.json", &want)
	if len(cases) == 0 || len(cases) != len(want) {
		t.Fatalf("got %d cases and %d results, want the same number and at least one", len(cases), len(want))
	}
	for i, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			t.Parallel()
			var prs []review.PR
			for _, from := range c.PRs {
				author, byApp := strings.CutPrefix(from.Author.Login, "app/")
				pr := review.PR{Number: from.Number, Author: author, ByApp: byApp}
				for _, a := range from.Assignees {
					pr.Assignees = append(pr.Assignees, a.Login)
				}
				prs = append(prs, pr)
			}
			transport := &pagesAsked{t: t, answers: c.Answers}
			client := newClient(transport)
			load := client.LoadThreads
			if c.Files {
				load = withFiles(client)
			}
			_, err := load(t.Context(), "yourorg/backend", prs)
			if (err != nil) != c.Fails {
				t.Errorf("error = %v, want one: %v", err, c.Fails)
			}

			got := legacyResult{Name: c.Name, Requests: transport.requests}
			got.State.Threads, got.State.Viewed = map[string]legacyThreads{}, map[string]legacyFiles{}
			var watched review.WatchList
			if c.Watch != "" {
				watched = review.NewWatchList([]string{c.Watch})
			}
			for _, pr := range prs {
				number := strconv.Itoa(pr.Number)
				if pr.Threads != nil {
					counts := pr.CountThreads("me", watched)
					result := legacyThreads{
						Mine: newLegacyCount(counts.Mine), Unwatched: newLegacyCount(counts.General),
						Watched: map[string]legacyCount{}, Truncated: pr.Threads.More,
					}
					for i, count := range counts.Watched {
						result.Watched[strings.ToLower(watched[i])] = newLegacyCount(count)
					}
					got.State.Threads[number] = result
				}
				if pr.Files != nil {
					got.State.Viewed[number] = legacyFiles{pr.Files.Viewed, pr.Files.Total(), pr.Files.More}
				}
			}
			if diff := cmp.Diff(want[i], got, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("mismatch (-gh-pr-tools +porthole):\n%s", diff)
			}
		})
	}
}

func readLegacy(t *testing.T, name string, into any) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "legacy", name))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, into); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
}

func TestAThreadHasEveryField(t *testing.T) {
	t.Parallel()
	client := newClient(reply(200, `{"data": {"repository": {"pr7": {"reviewThreads": {
		"pageInfo": {"hasNextPage": false, "endCursor": "abc"},
		"nodes": [
			{"id": "thread-1", "path": "main.go", "isResolved": true,
				"comments": {"totalCount": 3, "nodes": [{"author": {"login": "ann"}}]},
				"lastComments": {"nodes": [{"author": {"login": "bob"}, "url": "https://example.com/1", "createdAt": "2026-12-01T09:00:00Z", "bodyText": "Done"}]}},
			{"id": "thread-2", "path": "main.go", "isResolved": false,
				"comments": {"totalCount": 1, "nodes": [{"author": null}]},
				"lastComments": {"nodes": [{"author": null, "url": "https://example.com/2", "createdAt": "2026-12-02T09:00:00Z", "bodyText": ""}]}},
			{"id": "thread-3", "path": "main.go", "isResolved": false,
				"comments": {"totalCount": 0, "nodes": []}, "lastComments": {"nodes": []}},
			{"id": "thread-4", "path": "main.go", "isResolved": false,
				"comments": {"totalCount": 2, "nodes": [{"author": {"login": "ann"}}]}, "lastComments": {"nodes": [null]}}
		]}}}}}`))
	prs := []review.PR{{Number: 7}}
	if _, err := client.LoadThreads(t.Context(), "yourorg/backend", prs); err != nil {
		t.Fatal(err)
	}
	want := []review.PR{{Number: 7, Threads: &review.Threads{List: []review.Thread{
		{ID: "thread-1", Path: "main.go", Resolved: true, Opener: "ann", Comments: 3, Last: &review.Comment{
			Author: "bob", URL: "https://example.com/1", CreatedAt: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC), Text: "Done",
		}},
		{ID: "thread-2", Path: "main.go", Comments: 1, Last: &review.Comment{
			URL: "https://example.com/2", CreatedAt: time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC),
		}},
		{ID: "thread-3", Path: "main.go"},
		{ID: "thread-4", Path: "main.go", Opener: "ann", Comments: 2},
	}}}}
	if diff := cmp.Diff(want, prs); diff != "" {
		t.Errorf("PRs (-want +got):\n%s", diff)
	}
}

// withFiles is LoadThreadsAndFiles in the form of LoadThreads.
func withFiles(client *github.Client) func(context.Context, string, []review.PR) (map[int]string, error) {
	return func(ctx context.Context, repo string, prs []review.PR) (map[int]string, error) {
		threads, _, err := client.LoadThreadsAndFiles(ctx, repo, prs)
		return threads, err
	}
}

// The user has to be told what is missing and why, and must not be told that threads
// are missing when only files are.
func TestLoadThreadsAndFilesSaysWhatFailed(t *testing.T) {
	t.Parallel()
	const (
		noThreads = `"reviewThreads": {"pageInfo": {"hasNextPage": false}, "nodes": []}`
		oneFile   = `{"viewerViewedState": "VIEWED"}`
		morePages = `{"data": {"repository": {"pr7": {` + noThreads + `, "changedFiles": 101, "files": {"pageInfo": {"hasNextPage": true, "endCursor": "abc"}, "nodes": [` + oneFile + `]}}}}}`
	)
	tests := map[string]struct {
		answers              []string // an empty one is an outage
		threads, files       map[int]string
		hasThreads, hasFiles bool // whether the PR has its threads and its files, or some of them
	}{
		"the PR": {
			[]string{`{"data": {"repository": {"pr7": null}}, "errors": [{"path": ["repository", "pr7"], "message": "No access"}]}`},
			map[int]string{7: "No access"},
			map[int]string{7: "No access"},
			false, false,
		},
		"the threads, and not the files": {
			[]string{`{"data": {"repository": {"pr7": {"reviewThreads": null, "changedFiles": 1, "files": {"nodes": [` + oneFile + `]}}}}, "errors": [{"path": ["repository", "pr7", "reviewThreads"], "message": "Too slow"}]}`},
			map[int]string{7: "Too slow"},
			map[int]string{7: "Too slow"},
			false, false,
		},
		"the first page of files": {
			[]string{`{"data": {"repository": {"pr7": {` + noThreads + `, "changedFiles": 1, "files": null}}}, "errors": [{"path": ["repository", "pr7", "files"], "message": "Too slow"}]}`},
			map[int]string{},
			map[int]string{7: "Too slow"},
			true, false,
		},
		"a later page of files": {
			[]string{morePages, `{"data": {"repository": {"f7": {"files": null}}}, "errors": [{"path": ["repository", "f7", "files"], "message": "Too slow"}]}`},
			map[int]string{},
			map[int]string{7: "Too slow"},
			true, true,
		},
		// What came is shown, and one of the threads or files may be wrong or missing.
		"a part of a thread": {
			[]string{`{"data": {"repository": {"pr7": {"reviewThreads": {"nodes": [{"isResolved": false, "comments": {"totalCount": 2, "nodes": [{"author": {"login": "me"}}]}, "lastComments": null}]},
				"changedFiles": 1, "files": {"nodes": [` + oneFile + `]}}}}, "errors": [{"path": ["repository", "pr7", "reviewThreads", "nodes", 0, "lastComments"], "message": "Too slow"}]}`},
			map[int]string{7: "Too slow"},
			map[int]string{},
			true, true,
		},
		"one file": {
			[]string{`{"data": {"repository": {"pr7": {` + noThreads + `, "changedFiles": 1, "files": {"nodes": [null]}}}}, "errors": [{"path": ["repository", "pr7", "files", "nodes", 0], "message": "Too slow"}]}`},
			map[int]string{},
			map[int]string{7: "Too slow"},
			true, true,
		},
		"a part of a later page": {
			[]string{morePages, `{"data": {"repository": {"f7": {"files": {"nodes": [null]}}}}, "errors": [{"path": ["repository", "f7", "files", "nodes", 0], "message": "Too slow"}]}`},
			map[int]string{},
			map[int]string{7: "Too slow"},
			true, true,
		},
		"another PR": {
			[]string{`{"data": {"repository": {"pr7": {` + noThreads + `, "changedFiles": 1, "files": {"nodes": [` + oneFile + `]}}}}, "errors": [{"path": ["repository", "pr8", "files"], "message": "Too slow"}]}`},
			map[int]string{},
			map[int]string{},
			true, true,
		},
		"a later request": {
			[]string{morePages, ""},
			map[int]string{},
			map[int]string{7: "GitHub answered with 502 Bad Gateway"},
			true, true,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			client := newClient(roundTrip(func(req *http.Request) (*http.Response, error) {
				if len(tt.answers) == 0 {
					t.Fatal("there was one request too many")
				}
				answer := tt.answers[0]
				if tt.answers = tt.answers[1:]; answer == "" {
					return reply(502, "<html>")(req)
				}
				return reply(200, answer)(req)
			}))
			prs := []review.PR{{Number: 7}}
			threads, files, err := client.LoadThreadsAndFiles(t.Context(), "yourorg/backend", prs)
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(tt.threads, threads); diff != "" {
				t.Errorf("failures of the threads (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(tt.files, files); diff != "" {
				t.Errorf("failures of the files (-want +got):\n%s", diff)
			}
			if got := prs[0]; (got.Threads != nil) != tt.hasThreads || (got.Files != nil) != tt.hasFiles {
				t.Errorf("got the threads %+v and the files %+v, want threads: %v, and files: %v", got.Threads, got.Files, tt.hasThreads, tt.hasFiles)
			}
		})
	}
}

// A PR can come from an earlier lookup. Old threads would look like new ones.
func TestAFailedLookupLeavesNoOldThreads(t *testing.T) {
	t.Parallel()
	threads, files := &review.Threads{}, &review.Files{}
	tests := map[string]struct {
		status     int
		body       string
		files      bool
		want       review.PR
		wantReason map[int]string
		fails      bool
	}{
		"the PR is null": {
			200, `{"data": {"repository": {"pr7": null}}, "errors": [
				{"path": ["repository", "pr8"], "message": "About another PR"}, {"path": ["repository", "pr7"], "message": "No access"}]}`,
			true,
			review.PR{Number: 7},
			map[int]string{7: "No access"},
			false,
		},
		"only the files are null": {
			200, `{"data": {"repository": {"pr7": {"reviewThreads": {"nodes": []}, "files": null}}}}`,
			true,
			review.PR{Number: 7, Threads: &review.Threads{}},
			map[int]string{},
			false,
		},
		"the repo is null":       {200, `{"data": {"repository": null}}`, true, review.PR{Number: 7}, nil, true},
		"the request fails":      {502, "<html>", true, review.PR{Number: 7}, nil, true},
		"no files are asked for": {502, "<html>", false, review.PR{Number: 7, Files: files}, nil, true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			client := newClient(reply(tt.status, tt.body))
			load := client.LoadThreads
			if tt.files {
				load = withFiles(client)
			}
			prs := []review.PR{{Number: 7, Threads: threads, Files: files}}
			reasons, err := load(t.Context(), "yourorg/backend", prs)
			if (err != nil) != tt.fails {
				t.Errorf("error = %v, want one: %v", err, tt.fails)
			}
			if diff := cmp.Diff([]review.PR{tt.want}, prs); diff != "" {
				t.Errorf("PRs (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(tt.wantReason, reasons); diff != "" {
				t.Errorf("reasons (-want +got):\n%s", diff)
			}
		})
	}
}

func TestNoPRsNeedNoRequest(t *testing.T) {
	t.Parallel()
	client := newClient(roundTrip(func(*http.Request) (*http.Response, error) {
		t.Error("there was a request")
		return nil, errors.New("no answer")
	}))
	if _, _, err := client.LoadThreadsAndFiles(t.Context(), "yourorg/backend", nil); err != nil {
		t.Error(err)
	}
}

// A user who stops the command must not get a list that looks finished.
func TestLoadThreadsStopsWithTheContext(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	requests := 0
	client := newClient(roundTrip(func(req *http.Request) (*http.Response, error) {
		if requests++; requests > 1 {
			cancel()
			return nil, ctx.Err()
		}
		return reply(200, `{"data": {"repository": {"pr7": {"reviewThreads": {"pageInfo": {"hasNextPage": true, "endCursor": "abc"}, "nodes": []}}}}}`)(req)
	}))
	prs := []review.PR{{Number: 7}}
	if _, err := client.LoadThreads(ctx, "yourorg/backend", prs); !errors.Is(err, context.Canceled) || prs[0].Threads != nil || requests != 2 {
		t.Errorf("got the error %v, the threads %v and %d requests, want a canceled context after 2 requests", err, prs[0].Threads, requests)
	}
}
