package cli_test

import (
	"encoding/json/v2"
	"fmt"
	"net/http"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/ek-hystax/porthole/internal/replay"
)

// staleMachine is a machine with a recording of stale-branches. They are written by hand, and
// each has two pages, with branches that still exist and branches that are deleted.
func staleMachine(t *testing.T, recording string) *machine {
	t.Helper()
	m := newMachine(t, todoConfig)
	m.http, m.now = replay.New(t, filepath.Join("testdata", "recordings", recording)), tableTime
	return m
}

// The stored tables are what gh-pr-tools prints for the same answers of GitHub.
// testdata/legacy/stale-branches.sh says how to make them. They have no links.
func TestTheStaleBranchesMatchGhPrTools(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		recording string
		args      []string
	}{
		"default": {"stale-branches", nil},
		"--all":   {"stale-branches-all", []string{"--all"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			checkLegacyTable(t, tt.recording+".txt", runTableOf(t, staleMachine(t, tt.recording), "stale-branches", true, "", tt.args...), linkStalePRs)
		})
	}
}

var (
	stalePRNumber = regexp.MustCompile(`(?m)^\x1b\[32m#([0-9]+)\x1b\[0m`)
	stalePRURL    = regexp.MustCompile(`(?m)\x1b\[2m(https://github\.com/yourorg/backend/pull/[0-9]+)\x1b\[0m$`)
)

// linkStalePRs adds the links of Porthole to the first and the last column of an old table.
func linkStalePRs(old string) string {
	old = stalePRNumber.ReplaceAllString(old, "\x1b]8;;https://github.com/yourorg/backend/pull/$1\x1b\\$0\x1b]8;;\x1b\\")
	return stalePRURL.ReplaceAllString(old, "\x1b]8;;$1\x1b\\$0\x1b]8;;\x1b\\")
}

// The plain output is that of a pipe, which has no codes for links or colours.
func TestTheStaleBranchesTable(t *testing.T) {
	t.Parallel()
	for name, terminal := range map[string]bool{"stale-branches.txt": false, "stale-branches.colour.txt": true} {
		checkGolden(t, name, runTableOf(t, staleMachine(t, "stale-branches-all"), "stale-branches", terminal, "", "--all"))
	}
}

// manyClosedPRs is a fake GitHub with this many closed PRs, whose branches all exist. It gives
// out pages as the real one does: after 1000 PRs it says that there is no next page, and only
// the total tells that there are more.
type manyClosedPRs struct {
	total    int
	reopened int  // the number of a PR that is open again, or 0
	shifted  bool // another PR moves to the top after the first page
	searches []string
	sizes    []int // of the pages that were asked for
}

func (g *manyClosedPRs) RoundTrip(req *http.Request) (*http.Response, error) {
	var body struct {
		Variables struct {
			Search string `json:"search"`
			Size   int    `json:"size"`
			After  string `json:"after"`
		} `json:"variables"`
	}
	if err := json.UnmarshalRead(req.Body, &body); err != nil {
		return nil, err
	}
	g.searches, g.sizes = append(g.searches, body.Variables.Search), append(g.sizes, body.Variables.Size)
	first, _ := strconv.Atoi(strings.TrimPrefix(body.Variables.After, "cursor-"))
	last, reachable := first+body.Variables.Size, min(g.total, 1000)
	if body.Variables.Size > 100 || first > 0 && first == reachable {
		return nil, fmt.Errorf("the page after %q with %d PRs is of no use", body.Variables.After, body.Variables.Size)
	}
	last = min(last, reachable)
	var prs []string
	for n := first + 1; n <= last; n++ {
		number := n
		if g.shifted && first > 0 {
			number = n - 1
		}
		closedAt := `"2026-12-01T09:00:00Z"`
		if number == g.reopened {
			closedAt = "null"
		}
		prs = append(prs, fmt.Sprintf(`{"number": %d, "closedAt": %s, "headRef": {"id": "ref"}, "author": {"login": "ann"}}`, number, closedAt))
	}
	answer := fmt.Sprintf(`{"data": {"repository": {"nameWithOwner": "yourorg/backend"}, "viewer": {"login": "your-login"}, "search": {
		"issueCount": %d, "pageInfo": {"hasNextPage": %t, "endCursor": "cursor-%d"}, "nodes": [%s]}}}`, g.total, last < reachable, last, strings.Join(prs, ", "))
	return answers{"fake-config-token": {http.StatusOK, "repo, read:org", answer}}.RoundTrip(req)
}

func TestTheLimitOfStaleBranches(t *testing.T) {
	t.Parallel()
	hundreds := []int{100, 100, 100, 100, 100, 100, 100, 100, 100, 100}
	const (
		capped  = "prt: warning: only the 1000 most recently updated of 1200 closed PRs were looked at, because GitHub gives no more than 1000 results for a search. Older ones may be missing\n"
		limited = "prt: warning: only the %d most recently updated of %d closed PRs were looked at, because of --limit. Older ones may be missing\n"
	)
	for name, tt := range map[string]struct {
		total   int
		args    []string
		rows    int
		warning string
		sizes   []int
	}{
		"fewer PRs than a page":      {3, nil, 3, "", []int{100}},
		"--limit 5":                  {12, []string{"--limit", "5"}, 5, fmt.Sprintf(limited, 5, 12), []int{5}},
		"-L as the short form":       {12, []string{"-L5"}, 5, fmt.Sprintf(limited, 5, 12), []int{5}},
		"a limit of several pages":   {300, []string{"--limit=250"}, 250, fmt.Sprintf(limited, 250, 300), []int{100, 100, 50}},
		"exactly as many as --limit": {5, []string{"--limit", "5"}, 5, "", []int{5}},
		"more PRs than GitHub gives": {1200, nil, 1000, capped, hundreds},
		"exactly as many":            {1000, nil, 1000, "", hundreds},
		"a limit above the cap":      {1200, []string{"--limit", "99999999999999999999"}, 1000, capped, hundreds},
		"no PRs":                     {0, nil, 0, "", []int{100}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m, github := newMachine(t, todoConfig), &manyClosedPRs{total: tt.total}
			m.http = github
			lines := strings.Split(strings.TrimSuffix(runTableOf(t, m, "stale-branches", false, tt.warning, tt.args...), "\n"), "\n")
			check(t, "summary", fmt.Sprintf("%d of %[1]d closed PRs still have a branch", tt.rows), lines[0])
			check(t, "number of rows", tt.rows, len(lines)-3)
			check(t, "sizes of the pages", tt.sizes, github.sizes)
		})
	}
}

// GitHub picks the PRs, so only the text of the search shows a mistake.
func TestTheSearchesOfStaleBranches(t *testing.T) {
	t.Parallel()
	const closed = "is:closed sort:updated-desc repo:yourorg/backend type:pr"
	const own, others = "PR TITLE BRANCH MERGED CLOSED URL", "PR TITLE AUTHOR BRANCH MERGED CLOSED URL"
	for name, tt := range map[string]struct {
		args           []string
		search, header string
	}{
		"no flags":                     {nil, "author:@me " + closed, own},
		"--author":                     {[]string{"--author", "ann"}, "author:ann " + closed, others},
		"-a as the short form":         {[]string{"-a", "ann"}, "author:ann " + closed, others},
		"a login of a managed user":    {[]string{"--author=ann-b_yourorg"}, "author:ann-b_yourorg " + closed, others},
		"an app":                       {[]string{"--author", "app/dependabot"}, "author:app/dependabot " + closed, others},
		"an app as GitHub shows it":    {[]string{"--author", "dependabot[bot]"}, "author:dependabot[bot] " + closed, others},
		"a login of 39 characters":     {[]string{"--author", strings.Repeat("a", 39)}, "author:" + strings.Repeat("a", 39) + " " + closed, others},
		"--all":                        {[]string{"--all"}, closed, others},
		"--all=false asks for nothing": {[]string{"--all=false", "-a", "ann"}, "author:ann " + closed, others},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m, github := newMachine(t, todoConfig), &manyClosedPRs{total: 1}
			m.http = github
			table := cellsOf(strings.SplitN(runTableOf(t, m, "stale-branches", false, "", tt.args...), "\n", 3)[2])
			check(t, "searches", []string{tt.search}, github.searches)
			check(t, "header", tt.header, strings.Join(table[0], " "))
		})
	}
}

// With --author or --all, it does not matter who the token belongs to.
func TestStaleBranchesWithATokenOfSomeoneElse(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		args []string
		want string // a part of the error
	}{
		"their own PRs": {nil, "belongs to your-login, but the username of the profile is bob"},
		"--author":      {[]string{"--author", "ann"}, ""},
		"--all":         {[]string{"--all"}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newMachine(t, strings.Replace(todoConfig, "username: your-login", "username: bob", 1))
			m.http = &manyClosedPRs{total: 1}
			got := m.run(t, append([]string{"stale-branches", "-p", "backend"}, tt.args...)...)
			if (got.code == 0) != (tt.want == "") || !strings.Contains(got.stderr, tt.want) {
				t.Errorf("got %+v, want %q", got, tt.want)
			}
		})
	}
}

func TestStaleBranchesErrors(t *testing.T) {
	t.Parallel()
	page := func(repo, more, nodes, errors string) string {
		return `{"data": {"repository": ` + repo + `, "viewer": {"login": "your-login"}, "search": {"issueCount": 1,
			"pageInfo": {"hasNextPage": ` + more + `, "endCursor": "cursor-1"}, "nodes": [` + nodes + `]}}, "errors": [` + errors + `]}`
	}
	const repo, pr = `{"nameWithOwner": "yourorg/backend"}`, `{"number": 1, "headRef": {"id": "ref"}}`
	const noLimit, noLogin = "use a positive number without leading zeros", "use the login of a GitHub user"
	for name, tt := range map[string]struct {
		answers inTurn
		args    []string
		want    string
	}{
		"both --author and --all":      {nil, []string{"--author", "ann", "--all"}, "--author cannot be combined with --all"},
		"an empty --author":            {nil, []string{"--author", ""}, noLogin},
		"an --author with a space":     {nil, []string{"--author", "ann is:open"}, noLogin},
		"@me as the --author":          {nil, []string{"--author", "@me"}, noLogin},
		"a flag as the --author":       {nil, []string{"--author", "--all"}, noLogin},
		"an --author that is too long": {nil, []string{"--author", strings.Repeat("a", 40)}, noLogin},
		"an app without a name":        {nil, []string{"--author", "app/"}, noLogin},
		"an app named twice":           {nil, []string{"--author", "app/dependabot[bot]"}, noLogin},
		"an app and more":              {nil, []string{"--author", "app/dependabot is:open"}, noLogin},
		"a team as the --author":       {nil, []string{"--author", "yourorg/server-team"}, noLogin},
		"other brackets":               {nil, []string{"--author", "dependabot[app]"}, noLogin},
		"a --limit of 0":               {nil, []string{"--limit", "0"}, noLimit},
		"a negative --limit":           {nil, []string{"--limit=-5"}, noLimit},
		"a --limit with a zero":        {nil, []string{"--limit", "010"}, noLimit},
		"a --limit with a plus":        {nil, []string{"--limit", "+5"}, noLimit},
		"an empty --limit":             {nil, []string{"--limit", ""}, noLimit},
		"an argument":                  {nil, []string{"123"}, "123"},
		"--json":                       {nil, []string{"--json"}, "unknown flag: --json"},

		"the search fails twice":      {inTurn{"", ""}, nil, "find the closed PRs: GitHub answered with 502 Bad Gateway"},
		"the second page fails twice": {inTurn{page(repo, "true", pr, ""), "", ""}, nil, "find the closed PRs: GitHub answered with 502 Bad Gateway"},
		"a part of a page is missing": {
			inTurn{page(repo, "false", pr, `{"message": "Something went wrong", "path": ["search", "nodes", 1]}`)},
			nil, "GitHub did not return every PR: Something went wrong",
		},
		"a repo that is not there": {
			inTurn{page("null", "false", "", `{"type": "NOT_FOUND", "message": "Could not resolve", "path": ["repository"]}`)},
			nil, "GitHub has no repo yourorg/backend, or the token from",
		},
		"nobody the token belongs to": {
			inTurn{strings.Replace(page(repo, "false", pr, ""), `{"login": "your-login"}`, "null", 1)},
			nil, "GitHub did not say who the token from",
		},
		"a repo with a new name": {inTurn{page(`{"nameWithOwner": "yourorg/server"}`, "false", "", "")}, nil, "the repo yourorg/backend is now yourorg/server. Change it in the config file"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newMachine(t, todoConfig)
			m.http = &tt.answers
			got := m.run(t, append([]string{"stale-branches", "-p", "backend"}, tt.args...)...)
			if got.code != 1 || got.stdout != "" || !strings.Contains(got.stderr, tt.want) || len(tt.answers) > 0 {
				t.Errorf("got %+v, want exit code 1, no stdout and %q", got, tt.want)
			}
		})
	}
}

// The cap is not the reason when GitHub counts more PRs than it gives below the cap.
func TestStaleBranchesWithFewerPRsThanGitHubCounts(t *testing.T) {
	t.Parallel()
	m := newMachine(t, todoConfig)
	m.http = &inTurn{`{"data": {"repository": {"nameWithOwner": "yourorg/backend"}, "viewer": {"login": "your-login"},
		"search": {"issueCount": 2, "pageInfo": {"hasNextPage": false}, "nodes": [{"number": 1, "closedAt": "2026-12-01T09:00:00Z", "headRef": {"id": "ref"}}]}}}`}
	runTableOf(t, m, "stale-branches", false, "prt: warning: only the 1 most recently updated of 2 closed PRs were looked at, because GitHub did not return the others. Older ones may be missing\n")
}

// A page without PRs that promises another one must not go on for ever.
func TestStaleBranchesStopAtAnEmptyPage(t *testing.T) {
	t.Parallel()
	m := newMachine(t, todoConfig)
	m.http = &inTurn{`{"data": {"repository": {"nameWithOwner": "yourorg/backend"}, "viewer": {"login": "your-login"},
		"search": {"issueCount": 0, "pageInfo": {"hasNextPage": true, "endCursor": "cursor-0"}, "nodes": []}}}`}
	got := runTableOf(t, m, "stale-branches", true, "")
	check(t, "output", "\x1b[2m0\x1b[0m\x1b[2m of 0 closed PRs still have a branch\x1b[0m\n\n\x1b[2mPR  TITLE  BRANCH  MERGED  CLOSED  URL\x1b[0m\n", got)
}

// failingPages is a fake GitHub where the requests with these numbers, from 1 on, fail.
type failingPages struct {
	manyClosedPRs
	fail     map[int]roundTrip
	requests int
}

func (g *failingPages) RoundTrip(req *http.Request) (*http.Response, error) {
	g.requests++
	if fail := g.fail[g.requests]; fail != nil {
		return fail(req)
	}
	return g.manyClosedPRs.RoundTrip(req)
}

// failure is an answer with an error. headers are names with values.
func failure(status int, headers ...string) roundTrip {
	return func(req *http.Request) (*http.Response, error) {
		header := http.Header{}
		for i := 0; i < len(headers); i += 2 {
			header.Set(headers[i], headers[i+1])
		}
		return &http.Response{StatusCode: status, Header: header, Request: req, Body: http.NoBody}, nil
	}
}

// noAnswer waits until the client gives up.
func noAnswer(req *http.Request) (*http.Response, error) {
	<-req.Context().Done()
	return nil, req.Context().Err()
}

// A full scan has ten requests in a row, and one that fails must not take the others away.
func TestStaleBranchesTryAPageTwice(t *testing.T) {
	t.Parallel()
	outage := failure(http.StatusBadGateway)
	for name, tt := range map[string]struct {
		fail     map[int]roundTrip
		requests int
		want     string // a part of the error, or empty
	}{
		"an outage":                     {map[int]roundTrip{9: outage}, 11, ""},
		"no answer":                     {map[int]roundTrip{9: noAnswer}, 11, ""},
		"two pages":                     {map[int]roundTrip{1: outage, 10: noAnswer}, 12, ""},
		"the same page twice":           {map[int]roundTrip{9: outage, 10: outage}, 10, "GitHub answered with 502 Bad Gateway"},
		"no answer twice":               {map[int]roundTrip{9: noAnswer, 10: noAnswer}, 10, "GitHub did not answer in time"},
		"a mistake of ours":             {map[int]roundTrip{9: failure(http.StatusBadRequest)}, 9, "GitHub answered with 400 Bad Request"},
		"a rate limit":                  {map[int]roundTrip{9: failure(http.StatusTooManyRequests)}, 9, "GitHub's rate limit is reached. Try again in 1m0s"},
		"an outage with a time to wait": {map[int]roundTrip{9: failure(http.StatusServiceUnavailable, "Retry-After", "20")}, 9, "GitHub is not available. Try again in 20s"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) { // or a request without an answer takes 30 seconds
				m, github := newMachine(t, todoConfig), &failingPages{total: 1000, fail: tt.fail}
				m.http, m.now = github, tableTime
				got := m.run(t, "stale-branches", "-p", "backend")
				check(t, "requests", tt.requests, github.requests)
				if tt.want != "" {
					if got.code != 1 || got.stdout != "" || !strings.HasPrefix(got.stderr, "prt: find the closed PRs: "+tt.want) {
						t.Errorf("got %+v, want exit code 1, no stdout and %q", got, tt.want)
					}
					return
				}
				if got.code != 0 || got.stderr != "" || !strings.HasPrefix(got.stdout, "1000 of 1000 ") {
					t.Errorf("exit code = %d, stderr = %q, stdout starts with %.60q, want all 1000 PRs", got.code, got.stderr, got.stdout)
				}
			})
		})
	}
}

// When a PR further down is updated between two requests, it moves to the top. All others
// move down by one, so the last one of a page is also the first one of the next.
func TestStaleBranchesListAPROnceWhenThePagesShift(t *testing.T) {
	t.Parallel()
	const (
		warning = "prt: warning: only the %d most recently updated of %d closed PRs were looked at, because %s. Older ones may be missing\n"
		others  = "GitHub did not return the others"
	)
	for name, tt := range map[string]struct {
		total   int
		args    []string
		rows    int
		warning string
	}{
		"below the cap":      {150, nil, 149, fmt.Sprintf(warning, 149, 150, others)},
		"at the cap":         {1200, nil, 999, fmt.Sprintf(warning, 999, 1200, "GitHub gives no more than 1000 results for a search")},
		"at --limit":         {300, []string{"--limit", "150"}, 149, fmt.Sprintf(warning, 149, 300, "of --limit")},
		"as many as the cap": {1000, nil, 999, fmt.Sprintf(warning, 999, 1000, others)},
		"as many as --limit": {150, []string{"--limit", "150"}, 149, fmt.Sprintf(warning, 149, 150, others)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newMachine(t, todoConfig)
			m.http = &manyClosedPRs{total: tt.total, shifted: true}
			lines := strings.Split(strings.TrimSuffix(runTableOf(t, m, "stale-branches", false, tt.warning, tt.args...), "\n"), "\n")
			check(t, "summary", fmt.Sprintf("%d of %[1]d closed PRs still have a branch", tt.rows), lines[0])
			listed := map[string]int{}
			for _, line := range lines[3:] {
				listed[strings.Fields(line)[0]]++
			}
			check(t, "rows", tt.rows, len(lines)-3)
			check(t, "rows of #100", 1, listed["#100"])
		})
	}
}

// GitHub can find a PR as closed for a while after someone has opened it again. Its branch is
// in use, so it is not listed, and it does not count as a closed PR. It is no reason for a
// warning either.
func TestStaleBranchesLeaveOutAPRThatIsOpenAgain(t *testing.T) {
	t.Parallel()
	const warning = "prt: warning: only the %d most recently updated of %d closed PRs were looked at, because %s. Older ones may be missing\n"
	for name, tt := range map[string]struct {
		total   int
		args    []string
		rows    int
		warning string
	}{
		"all were looked at": {3, nil, 2, ""},
		"as many as --limit": {5, []string{"--limit", "5"}, 4, ""},
		"more than --limit":  {12, []string{"--limit", "5"}, 4, fmt.Sprintf(warning, 4, 11, "of --limit")},
		"more than the cap":  {1200, nil, 999, fmt.Sprintf(warning, 999, 1199, "GitHub gives no more than 1000 results for a search")},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newMachine(t, todoConfig)
			m.http = &manyClosedPRs{total: tt.total, reopened: 2}
			lines := strings.Split(strings.TrimSuffix(runTableOf(t, m, "stale-branches", false, tt.warning, tt.args...), "\n"), "\n")
			check(t, "summary", fmt.Sprintf("%d of %[1]d closed PRs still have a branch", tt.rows), lines[0])
			check(t, "number of rows", tt.rows, len(lines)-3)
			for _, line := range lines[3:] {
				if strings.HasPrefix(line, "#2 ") {
					t.Errorf("got %q, want no row for the PR that is open again", line)
				}
			}
		})
	}
}

// GitHub does not care about upper and lower case in the name of a repo, so it has not moved.
func TestStaleBranchesOfARepoInOtherCase(t *testing.T) {
	t.Parallel()
	m := newMachine(t, strings.Replace(todoConfig, "yourorg/backend", "YourOrg/backend", 1))
	m.http = &manyClosedPRs{total: 1}
	if got := runTableOf(t, m, "stale-branches", false, ""); !strings.HasPrefix(got, "1 of 1 ") {
		t.Errorf("got %q, want one PR", got)
	}
}

func TestStaleBranchesUseTheTokenFromTheEnvironment(t *testing.T) {
	t.Parallel()
	m := newMachine(t, todoConfig)
	m.env["GH_TOKEN"] = "fake-env-token"
	var sent []string
	m.http = roundTrip(func(req *http.Request) (*http.Response, error) {
		sent = append(sent, req.Header.Get("Authorization"))
		req.Header.Set("Authorization", "Bearer fake-config-token") // the one the fake knows
		return (&manyClosedPRs{total: 1}).RoundTrip(req)
	})
	runTableOf(t, m, "stale-branches", false, "")
	check(t, "tokens", []string{"Bearer fake-env-token"}, sent)
}
