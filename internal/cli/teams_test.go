package cli_test

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/go-cmp/cmp"
)

// teamGitHub is a fake GitHub that knows several accounts and their teams. Each
// team is asked to review one PR, with the number that prs has for it.
type teamGitHub struct {
	viewers map[string]string // logins by token
	// answers to the lookup of teams, by organization and login. An empty one is an
	// outage.
	teams map[string]string
	prs   map[string]string // numbers by the name of the team, or "outage"
	more  string            // "true" when each search finds more PRs than its limit
	// approver has approved every PR, if there is one.
	approver string
	branch   string // of every PR
	// members are the logins on each page of the members of any team.
	members [][]string

	mu       sync.Mutex
	asked    []string // what the requests were about
	searches []string // the whole text of each search
	running  int      // searches that have no answer yet
	most     int      // the most that ran at the same time
}

func (g *teamGitHub) RoundTrip(req *http.Request) (*http.Response, error) {
	defer req.Body.Close()
	var body struct {
		OperationName string         `json:"operationName"`
		Variables     map[string]any `json:"variables"`
	}
	if err := json.UnmarshalRead(req.Body, &body); err != nil {
		return nil, err
	}
	token := strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer ")
	text := func(name string) string { value, _ := body.Variables[name].(string); return value }
	about, answer := body.OperationName, ""
	switch body.OperationName {
	case "SearchPRs":
		g.mu.Lock()
		g.running++
		g.most = max(g.most, g.running)
		g.mu.Unlock()
		time.Sleep(5 * time.Millisecond) // so that searches overlap when they can
		defer func() {
			g.mu.Lock()
			g.running--
			g.mu.Unlock()
		}()
		who, _, _ := strings.Cut(text("search"), " ")
		about = who
		var found []string
		if team, ok := strings.CutPrefix(who, "team-review-requested:"); ok {
			number := g.prs[team]
			if number == "outage" {
				break
			}
			approval := ""
			if g.approver != "" {
				approval = `{"state": "APPROVED", "submittedAt": "2026-12-01T09:00:00Z", "author": {"login": "` + g.approver + `"}}`
			}
			found = append(found, `{"number": `+number+`, "headRefName": "`+g.branch+`", "createdAt": "2026-12-01T09:00:00Z", "updatedAt": "2026-12-01T09:00:00Z",
				"reviewRequests": {"nodes": [{"requestedReviewer": {"combinedSlug": "`+team+`"}}]}, "reviews": {"nodes": [`+approval+`]}}`)
		}
		answer = `{"data": {"repository": {"nameWithOwner": "` + text("owner") + "/" + text("name") + `"}, "viewer": {"login": "` + g.viewers[token] + `"},
			"search": {"pageInfo": {"hasNextPage": ` + g.more + `}, "nodes": [` + strings.Join(found, ", ") + `]}}}`
	case "Teams":
		about = "teams of " + text("login") + " in " + text("org")
		answer = g.teams[text("org")+"/"+text("login")]
	case "ReviewThreads":
		// The threads do not matter here, and a missing PR would give a warning.
		var threads []string
		for _, number := range g.prs {
			threads = append(threads, `"pr`+number+`": `+noDetails)
		}
		answer = `{"data": {"repository": {` + strings.Join(threads, ", ") + `}}}`
	case "TeamMembers":
		page, _ := strconv.Atoi(text("after"))
		about = fmt.Sprintf("page %d of the members of %s/%s", page+1, text("org"), text("team"))
		if page < len(g.members) {
			var nodes []string
			for _, login := range g.members[page] {
				nodes = append(nodes, `{"login": "`+login+`"}`)
			}
			answer = fmt.Sprintf(`{"data": {"organization": {"team": {"members": {"pageInfo": {"hasNextPage": %v, "endCursor": "%d"}, "nodes": [%s]}}}}}`,
				page+1 < len(g.members), page+1, strings.Join(nodes, ", "))
		}
	}
	g.mu.Lock()
	g.asked = append(g.asked, about)
	if search := text("search"); search != "" {
		g.searches = append(g.searches, search)
	}
	g.mu.Unlock()
	r := response{http.StatusOK, "repo, read:org", answer}
	if answer == "" {
		r.status = http.StatusBadGateway
	}
	return answers{token: r}.RoundTrip(req)
}

// requests returns what was asked since the last call, in alphabetical order,
// because the searches for teams run at the same time.
func (g *teamGitHub) requests() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	asked := g.asked
	g.asked = nil
	slices.Sort(asked)
	return asked
}

// onTeams is the answer for someone who is on these teams.
func onTeams(names ...string) string {
	nodes := make([]string, len(names))
	for i, name := range names {
		nodes[i] = `{"combinedSlug": "` + name + `", "ancestors": {"nodes": []}, "members": {"pageInfo": {"hasNextPage": false}, "nodes": [{"login": "ann"}]}}`
	}
	return `{"data": {"repositoryOwner": {"__typename": "Organization", "teams": {"pageInfo": {"hasNextPage": false}, "nodes": [` + strings.Join(nodes, ", ") + `]}}}}`
}

// newTeamGitHub has two accounts. Ann is on teams of two organizations.
func newTeamGitHub() *teamGitHub {
	return &teamGitHub{
		viewers: map[string]string{"fake-token-of-ann": "ann", "fake-token-of-bob": "bob"},
		teams: map[string]string{
			"yourorg/ann":  onTeams("yourorg/web"),
			"yourorg/bob":  onTeams("yourorg/ops"),
			"otherorg/ann": onTeams("otherorg/docs"),
		},
		prs:  map[string]string{"yourorg/web": "1", "yourorg/ops": "2", "otherorg/docs": "3"},
		more: "false",
	}
}

const teamProfiles = `
profiles:
  ann: {repo: yourorg/backend, github: {token: fake-token-of-ann}}
  bob: {repo: yourorg/backend, github: {token: fake-token-of-bob}}
  other: {repo: otherorg/site, github: {token: fake-token-of-ann}}
`

// todoNumbers runs todo and returns the numbers of the PRs in the document. They
// must all be requested from the user. The run must print these warnings.
func todoNumbers(t *testing.T, m *machine, profile string, warnings ...string) []int {
	t.Helper()
	got := m.run(t, "todo", "--json", "-p", profile)
	want := ""
	for _, warning := range warnings {
		want += "prt: warning: " + warning + "\n"
	}
	if got.code != 0 || got.stderr != want {
		t.Fatalf("exit code = %d, stderr = %q, want 0 and %q", got.code, got.stderr, want)
	}
	var document struct {
		PRs []struct {
			Number          int  `json:"number"`
			RequestedFromMe bool `json:"requestedFromMe"`
		} `json:"prs"`
	}
	if err := json.Unmarshal([]byte(got.stdout), &document); err != nil {
		t.Fatal(err)
	}
	var list []int
	for _, pr := range document.PRs {
		list = append(list, pr.Number)
		if !pr.RequestedFromMe {
			t.Errorf("requestedFromMe of #%d is false", pr.Number)
		}
	}
	return list
}

func check[T any](t *testing.T, what string, want, got T) {
	t.Helper()
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("%s (-want +got):\n%s", what, diff)
	}
}

func TestTeamsComeFromTheCacheUntilTheyExpire(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	const minute, hour = time.Minute, time.Hour
	tests := map[string]struct {
		preferences string
		after       []time.Duration // when todo runs
		asks        []bool          // whether that run asks for the teams
	}{
		"one hour by default":  {"", []time.Duration{0, 0, 59 * minute, hour, hour + 59*minute, 2 * hour}, []bool{true, false, false, true, false, true}},
		"the lifetime is set":  {"preferences: {team_cache: 5m}\n", []time.Duration{0, 4 * minute, 5 * minute}, []bool{true, false, true}},
		"0 bypasses the cache": {"preferences: {team_cache: 0}\n", []time.Duration{0, 0, minute}, []bool{true, true, true}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake := newTeamGitHub()
			m := newMachine(t, tt.preferences+teamProfiles)
			m.http = fake
			for i, after := range tt.after {
				m.now = start.Add(after)
				check(t, "PRs", []int{1}, todoNumbers(t, m, "ann"))
				// What is known about PRs is never kept.
				want := []string{"ReviewThreads", "involves:@me", "team-review-requested:yourorg/web"}
				if tt.asks[i] {
					want = append(want, "teams of ann in yourorg")
				}
				check(t, fmt.Sprintf("requests after %v", after), want, fake.requests())
			}
		})
	}
}

// The bypass must not use what an earlier run has left, and must leave nothing.
func TestABypassedCacheIsNeitherReadNorWritten(t *testing.T) {
	t.Parallel()
	fake := newTeamGitHub()
	m := newMachine(t, "preferences: {team_cache: 0}\n"+teamProfiles)
	m.http = fake
	todoNumbers(t, m, "ann")
	if files := cachedFiles(t, m); len(files) != 0 {
		t.Errorf("the cache has %v, want nothing", files)
	}

	writeFile(t, m.env["PORTHOLE_CONFIG"], teamProfiles)
	todoNumbers(t, m, "ann")
	fake.teams["yourorg/ann"] = onTeams("yourorg/ops")
	check(t, "PRs with the cache", []int{1}, todoNumbers(t, m, "ann"))
	writeFile(t, m.env["PORTHOLE_CONFIG"], "preferences: {team_cache: 0}\n"+teamProfiles)
	check(t, "PRs without the cache", []int{2}, todoNumbers(t, m, "ann"))
}

func TestAccountsAndOrganizationsDoNotShareCachedTeams(t *testing.T) {
	t.Parallel()
	fake := newTeamGitHub()
	m := newMachine(t, teamProfiles)
	m.http = fake
	for _, run := range []string{"first", "second"} {
		for profile, want := range map[string]int{"ann": 1, "bob": 2, "other": 3} {
			check(t, "PRs of the profile "+profile+" in the "+run+" run", []int{want}, todoNumbers(t, m, profile))
		}
		var teams []string
		for _, about := range fake.requests() {
			if strings.HasPrefix(about, "teams of ") {
				teams = append(teams, about)
			}
		}
		var want []string
		if run == "first" {
			want = []string{"teams of ann in otherorg", "teams of ann in yourorg", "teams of bob in yourorg"}
		}
		check(t, "lookups of teams in the "+run+" run", want, teams)
	}
}

// cachedFiles returns the texts of the files in the cache, by their paths.
func cachedFiles(t *testing.T, m *machine) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(m.env["XDG_CACHE_HOME"], func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		text, err := os.ReadFile(path)
		files[path] = string(text)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestTheCacheHoldsNoToken(t *testing.T) {
	t.Parallel()
	m := newMachine(t, teamProfiles)
	m.http = newTeamGitHub()
	todoNumbers(t, m, "ann")
	todoNumbers(t, m, "bob")
	files := cachedFiles(t, m)
	if len(files) != 2 {
		t.Errorf("the cache has %d files, want 2", len(files))
	}
	for path, text := range files {
		if strings.Contains(path+text, "fake-token") {
			t.Errorf("the token is in %s:\n%s", path, text)
		}
	}
}

// Without the teams PRs are missing. The user has to be told, and the next run has
// to try again.
func TestAFailedLookupOfTeamsIsToldAndNotCached(t *testing.T) {
	t.Parallel()
	fake := newTeamGitHub()
	known := fake.teams["yourorg/ann"]
	m := newMachine(t, teamProfiles)
	m.http = fake

	fake.teams["yourorg/ann"] = ""
	check(t, "PRs without the teams", nil, todoNumbers(t, m, "ann",
		"your teams are not known, so a PR that asks only a team of yours may be missing, or be listed as not requested from you: GitHub answered with 502 Bad Gateway"))

	if files := cachedFiles(t, m); len(files) != 0 {
		t.Errorf("the cache has %v, want nothing", files)
	}

	fake.teams["yourorg/ann"] = known
	check(t, "PRs after the outage", []int{1}, todoNumbers(t, m, "ann"))
}

// withLargeTeam gives the team of ann more members than the lookup of teams returns.
func withLargeTeam(g *teamGitHub) *teamGitHub {
	g.teams["yourorg/ann"] = strings.Replace(g.teams["yourorg/ann"],
		`"members": {"pageInfo": {"hasNextPage": false}`, `"members": {"pageInfo": {"hasNextPage": true, "endCursor": "abc"}`, 1)
	return g
}

// approvalsShown runs todo and returns the cells of the column APPROVALS. The run must
// print these warnings.
func approvalsShown(t *testing.T, m *machine, warnings ...string) []string {
	t.Helper()
	got := m.run(t, "todo", "-p", "ann")
	want := ""
	for _, warning := range warnings {
		want += "prt: warning: " + warning + "\n"
	}
	if got.code != 0 || got.stderr != want {
		t.Fatalf("exit code = %d, stderr = %q, want 0 and %q", got.code, got.stderr, want)
	}
	var cells []string
	for _, row := range cellsOf(got.stdout)[1:] {
		cells = append(cells, row[5])
	}
	return cells
}

// The one who approved is on the second page of the members. GitHub is asked
// for the members last, so that none of its other answers has to wait for them.
func TestTheTableKnowsEveryMemberOfALargeTeam(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	fake := withLargeTeam(newTeamGitHub())
	fake.approver, fake.members = "eve", [][]string{{"ann", "bob"}, {"eve"}}
	m := newMachine(t, teamProfiles)
	m.http, m.now = fake, start
	always := []string{"ReviewThreads", "involves:@me", "team-review-requested:yourorg/web"}
	members := []string{"page 1 of the members of yourorg/web", "page 2 of the members of yourorg/web"}
	sorted := func(lists ...[]string) []string { return slices.Sorted(slices.Values(slices.Concat(lists...))) }

	// The entry that the JSON document leaves lacks the members.
	todoNumbers(t, m, "ann")
	check(t, "requests for the document", sorted(always, []string{"teams of ann in yourorg"}), fake.requests())
	m.now = start.Add(30 * time.Minute)
	check(t, "approvals", []string{"1/1 (team 1)"}, approvalsShown(t, m))
	asked := slices.Clone(fake.asked)
	check(t, "last requests", members, asked[len(asked)-2:])
	check(t, "requests for the table", sorted(always, members), fake.requests())

	check(t, "approvals with the cache", []string{"1/1 (team 1)"}, approvalsShown(t, m))
	check(t, "requests with the cache", always, fake.requests())

	// The list of teams is as old as before.
	m.now = start.Add(time.Hour)
	approvalsShown(t, m)
	check(t, "requests after an hour", sorted(always, members, []string{"teams of ann in yourorg"}), fake.requests())
}

// The members take 5 seconds here, and Jira never answers. The two waits must overlap.
func TestTheMembersOfALargeTeamDoNotWaitForJira(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		fake := withLargeTeam(newTeamGitHub())
		fake.branch, fake.approver, fake.members = "PROJ-7", "eve", [][]string{{"ann", "eve"}}
		m := newMachine(t, "jira: {site: https://yourorg.atlassian.net, email: you@example.com, token: fake-jira-token}\n"+teamProfiles)
		m.http = roundTrip(func(req *http.Request) (*http.Response, error) {
			if req.URL.Host != "api.github.com" {
				<-req.Context().Done()
				return nil, req.Context().Err()
			}
			body, err := io.ReadAll(req.Body)
			if err != nil {
				return nil, err
			}
			if strings.Contains(string(body), `"operationName":"TeamMembers"`) {
				time.Sleep(5 * time.Second)
			}
			req.Body = io.NopCloser(bytes.NewReader(body))
			return fake.RoundTrip(req)
		})
		start := time.Now()
		check(t, "approvals", []string{"1/1 (team 1)"}, approvalsShown(t, m, "the ticket statuses are missing: no answer from Jira in time"))
		check(t, "time", 20*time.Second, time.Since(start).Truncate(time.Second))
	})
}

func TestTheTableSaysWhenATeamNumberMayBeTooSmall(t *testing.T) {
	t.Parallel()
	const (
		start    = "#1 may have more approvals from your teams than the table says: "
		noMember = "not every member of yourorg/web is known (GitHub answered with 502 Bad Gateway)"
		manyMore = "only the first 100 of your teams are looked at"
		manyPRs  = "you are on more than 100 teams, and only the first 100 are looked at. A PR that asks another one may be missing, or be listed as not requested from you"
	)
	moreTeams := func(g *teamGitHub) *teamGitHub {
		g.teams["yourorg/ann"] = strings.Replace(g.teams["yourorg/ann"], `"teams": {"pageInfo": {"hasNextPage": false}`, `"teams": {"pageInfo": {"hasNextPage": true}`, 1)
		return g
	}
	for name, tt := range map[string]struct {
		fake     *teamGitHub
		approver string
		want     string
		warnings []string
	}{
		"a page of members fails": {withLargeTeam(newTeamGitHub()), "eve", "1/1 (team 0+)", []string{start + noMember}},
		"more than 100 teams":     {moreTeams(newTeamGitHub()), "eve", "1/1 (team 0+)", []string{manyPRs, start + manyMore}},
		"both":                    {moreTeams(withLargeTeam(newTeamGitHub())), "eve", "1/1 (team 0+)", []string{manyPRs, start + noMember + "; " + manyMore}},
		// The members that are missing change nothing here, so nobody asks for them.
		"every approver is known": {withLargeTeam(newTeamGitHub()), "ann", "1/1 (team 1)", nil},
		"nobody has approved":     {withLargeTeam(newTeamGitHub()), "", "0/1 (team 0)", nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tt.fake.approver = tt.approver
			m := newMachine(t, teamProfiles)
			m.http = tt.fake
			failed := slices.ContainsFunc(tt.warnings, func(w string) bool { return strings.Contains(w, noMember) })
			for range 2 { // what failed is asked for again, with the teams from the cache
				check(t, "approvals", []string{tt.want}, approvalsShown(t, m, tt.warnings...))
				if asked := slices.Contains(tt.fake.requests(), "page 1 of the members of yourorg/web"); asked != failed {
					t.Errorf("asked for the members: %v, want %v", asked, failed)
				}
			}
		})
	}
}

// The members of a large team are stored later than the teams.
func TestTheMembersOfALargeTeamWithoutACache(t *testing.T) {
	t.Parallel()
	members := func(m *machine) *teamGitHub {
		fake := withLargeTeam(newTeamGitHub())
		fake.approver, fake.members = "eve", [][]string{{"ann", "eve"}}
		m.http = fake
		return fake
	}
	t.Run("the cache is off", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t, "preferences: {team_cache: 0}\n"+teamProfiles)
		members(m)
		check(t, "approvals", []string{"1/1 (team 1)"}, approvalsShown(t, m))
		if files := cachedFiles(t, m); len(files) != 0 {
			t.Errorf("the cache has %v, want nothing", files)
		}
	})
	t.Run("the cache can only be read", func(t *testing.T) {
		t.Parallel()
		if runtime.GOOS == "windows" || os.Getuid() == 0 {
			t.Skip("the mode of a directory stops nobody here")
		}
		m := newMachine(t, teamProfiles)
		fake := members(m)
		todoNumbers(t, m, "ann")
		fake.requests()
		directory := filepath.Join(m.env["XDG_CACHE_HOME"], "porthole")
		if err := os.Chmod(directory, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(directory, 0o700) })
		got := m.run(t, "todo", "-p", "ann")
		if want := "prt: warning: the members of your large teams are not cached, so every run asks GitHub for them: "; got.code != 0 ||
			!strings.HasPrefix(got.stderr, want) || strings.Count(got.stderr, "\n") != 1 || !strings.Contains(got.stdout, "1/1 (team 1)") {
			t.Errorf("got %+v, want the table and only the warning %q", got, want)
		}
		if slices.Contains(fake.requests(), "teams of ann in yourorg") {
			t.Error("the teams did not come from the cache")
		}
	})
}

// A stopped command must not print a table that looks finished.
func TestTheTableIsNotPrintedAfterAStop(t *testing.T) {
	t.Parallel()
	for during, want := range map[string]string{
		"ReviewThreads": "look up the review threads and viewed files",
		"Checks":        "look up the CI checks",
		"SizeAndMerge":  "look up the sizes and merge states",
		"TeamMembers":   "look up the members of your teams",
	} {
		t.Run(during, func(t *testing.T) {
			t.Parallel()
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			fake := withLargeTeam(newTeamGitHub())
			fake.approver = "eve"
			m := newMachine(t, teamProfiles)
			m.ctx = ctx
			m.http = roundTrip(func(req *http.Request) (*http.Response, error) {
				body, err := io.ReadAll(req.Body)
				if err != nil {
					return nil, err
				}
				if strings.Contains(string(body), `"operationName":"`+during+`"`) {
					stop()
					return nil, ctx.Err()
				}
				req.Body = io.NopCloser(bytes.NewReader(body))
				return fake.RoundTrip(req)
			})
			got := m.run(t, "todo", "--long", "-p", "ann")
			if got.code != 1 || got.stdout != "" || !strings.HasSuffix(got.stderr, "prt: "+want+": context canceled\n") {
				t.Errorf("got %+v, want an error that ends with %q", got, want)
			}
		})
	}
}

// The document does not say who is on a team, so the rest of a large team must cost
// nothing, and must not stop the command when GitHub does not give it.
func TestTodoDoesNotAskForTheRestOfALargeTeam(t *testing.T) {
	t.Parallel()
	fake := withLargeTeam(newTeamGitHub())
	fake.approver = "eve"
	m := newMachine(t, teamProfiles)
	m.http = fake
	want := []string{"ReviewThreads", "involves:@me", "team-review-requested:yourorg/web"}
	check(t, "PRs", []int{1}, todoNumbers(t, m, "ann"))
	check(t, "requests", append(slices.Clone(want), "teams of ann in yourorg"), fake.requests())
	check(t, "PRs with the cache", []int{1}, todoNumbers(t, m, "ann"))
	check(t, "requests with the cache", want, fake.requests())
}

// A stopped command must not go on and print a list without the teams.
func TestTodoStoppedDuringTheTeamLookupPrintsNothing(t *testing.T) {
	t.Parallel()
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	search := &inTurn{searchAnswer()}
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
	if want := (result{1, "", "prt: look up your teams: context canceled\n"}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestTodoSaysWhenTheCacheCannotBeUsed(t *testing.T) {
	t.Parallel()
	m := newMachine(t, teamProfiles)
	m.http = newTeamGitHub()
	m.env["XDG_CACHE_HOME"], m.env["LocalAppData"] = "", ""
	got := m.run(t, "todo", "--json", "-p", "ann")
	if want := "prt: warning: your teams are not cached, so every run asks GitHub for them: cannot tell where the cache is: "; got.code != 0 ||
		!strings.HasPrefix(got.stderr, want) || strings.Count(got.stderr, "\n") != 1 || !strings.Contains(got.stdout, `"number":1,`) {
		t.Errorf("got %+v, want the PR and only the warning %q", got, want)
	}
}

// GitHub gives the first 100 teams, and the first 30 PRs of each search.
func TestTodoSaysWhenThereAreMoreTeamsOrPRs(t *testing.T) {
	t.Parallel()
	fake := newTeamGitHub()
	fake.more = "true"
	fake.teams["yourorg/ann"] = strings.Replace(onTeams("yourorg/web", "yourorg/ops"), `"hasNextPage": false`, `"hasNextPage": true`, 1)
	m := newMachine(t, teamProfiles)
	m.http = fake
	for range 2 { // the second time with the teams from the cache
		check(t, "PRs", []int{1, 2}, todoNumbers(t, m, "ann",
			"more than 30 open PRs involve you. Only the 30 oldest are looked at, so newer ones may be missing",
			"more than 30 open PRs ask for a review of yourorg/web, yourorg/ops. Only the 30 oldest of each are looked at, so newer ones may be missing",
			"you are on more than 100 teams, and only the first 100 are looked at. A PR that asks another one may be missing, or be listed as not requested from you"))
	}
}

// There are more teams than searches that may run at the same time.
func TestEveryTeamHasItsSearch(t *testing.T) {
	t.Parallel()
	fake := newTeamGitHub()
	var names []string
	var want []int
	for i := range 9 {
		name := fmt.Sprintf("yourorg/team-%d", i)
		names, want = append(names, name), append(want, 10+i)
		fake.prs[name] = fmt.Sprint(10 + i)
	}
	fake.teams["yourorg/ann"] = onTeams(names...)
	m := newMachine(t, teamProfiles)
	m.http = fake
	check(t, "PRs", want, todoNumbers(t, m, "ann"))
	if fake.most > 4 {
		t.Errorf("%d searches ran at the same time, want at most 4", fake.most)
	}
}

func TestTheSearchForATeamHasTheFiltersOfTheOther(t *testing.T) {
	t.Parallel()
	for flag, want := range map[string]string{
		"--include-drafts=false": " is:open -is:draft -author:@me sort:created-asc repo:yourorg/backend type:pr",
		"--include-drafts":       " is:open -author:@me sort:created-asc repo:yourorg/backend type:pr",
	} {
		t.Run(flag, func(t *testing.T) {
			t.Parallel()
			fake := newTeamGitHub()
			m := newMachine(t, teamProfiles)
			m.http = fake
			if got := m.run(t, "todo", "--json", "-p", "ann", flag); got.code != 0 || got.stderr != "" {
				t.Fatalf("got %+v, want success", got)
			}
			check(t, "searches", []string{"involves:@me" + want, "team-review-requested:yourorg/web" + want}, fake.searches)
		})
	}
}

// A list that lacks the PRs of one team would look whole.
func TestTodoFailsWhenTheSearchForATeamFails(t *testing.T) {
	t.Parallel()
	fake := newTeamGitHub()
	fake.teams["yourorg/ann"] = onTeams("yourorg/web", "yourorg/ops")
	fake.prs["yourorg/ops"] = "outage"
	m := newMachine(t, teamProfiles)
	m.http = fake
	got := m.run(t, "todo", "--json", "-p", "ann")
	if want := (result{1, "", "prt: find the PRs that ask the team yourorg/ops: GitHub answered with 502 Bad Gateway\n"}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

// The organization of a profile need not be the owner of its repo.
func TestTheTeamsAreThoseOfTheOrgInTheProfile(t *testing.T) {
	t.Parallel()
	fake := newTeamGitHub()
	m := newMachine(t, "profiles: {fork: {repo: ann/backend, org: yourorg, github: {token: fake-token-of-ann}}}")
	m.http = fake
	check(t, "PRs", []int{1}, todoNumbers(t, m, "fork"))
}
