package cli_test

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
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
			found = append(found, `{"number": `+number+`, "createdAt": "2026-12-01T09:00:00Z", "updatedAt": "2026-12-01T09:00:00Z",
				"reviewRequests": {"nodes": [{"requestedReviewer": {"combinedSlug": "`+team+`"}}]}}`)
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
			threads = append(threads, `"pr`+number+`": {"reviewThreads": {"pageInfo": {"hasNextPage": false}, "nodes": []}}`)
		}
		answer = `{"data": {"repository": {` + strings.Join(threads, ", ") + `}}}`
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

// The document does not say who is on a team, so the rest of a large team must cost
// nothing, and must not stop the command when GitHub does not give it.
func TestTodoDoesNotAskForTheRestOfALargeTeam(t *testing.T) {
	t.Parallel()
	fake := newTeamGitHub()
	fake.teams["yourorg/ann"] = strings.Replace(fake.teams["yourorg/ann"],
		`"members": {"pageInfo": {"hasNextPage": false}`, `"members": {"pageInfo": {"hasNextPage": true, "endCursor": "abc"}`, 1)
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
