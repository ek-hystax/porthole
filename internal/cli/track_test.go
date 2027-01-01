package cli_test

import (
	"cmp"
	"encoding/json/v2"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	gocmp "github.com/google/go-cmp/cmp"

	"github.com/ek-hystax/porthole/internal/cli"
	"github.com/ek-hystax/porthole/internal/replay"
)

// namedInTrack are the arguments for the recordings whose names start with "track-named".
// PROJ-34 stands for PRs 502 and 510, and GitHub also finds two others for it. PROJ-99 has no
// PR, there is no PR 599, and PR 502 is there twice.
var namedInTrack = []string{"501", "PROJ-34", "503", "https://github.com/yourorg/backend/pull/504/files", "505", "599", "proj-99", "506", "#507", "502"}

const (
	openWarnings = "prt: warning: yourorg/backend has more than 4 open PRs, and only the 4 oldest are shown. Use a higher --limit to see more\n"
	noTicketPR   = "prt: warning: no PR names PROJ-99 in its title yet\n"
	// gh-pr-tools goes on after both of these too.
	namedWarnings = `prt: warning: there is no PR #599 in yourorg/backend
prt: warning: GitHub did not return the review threads of #507: Could not resolve to a PullRequest with the number of 507.
`
)

// The stored documents are what gh-pr-tools prints for the same answers of GitHub and Jira.
// testdata/legacy/SOURCE says where they come from.
func TestTrackJSONMatchesGhPrTools(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		file, config string
		recordings   []string
		warnings     string
		args         []string
	}{
		"the open PRs":          {"track.json", siteConfig, []string{"track-open", "track-open-sizes"}, openWarnings, []string{"--limit", "4"}},
		"named PRs and tickets": {"track-named.json", accountConfig, []string{"track-named", "track-named-sizes", "track-named-json"}, namedWarnings, namedInTrack},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			stored, err := os.ReadFile(filepath.Join("testdata", "legacy", tt.file))
			if err != nil {
				t.Fatal(err)
			}
			got := mineMachine(t, tt.config, tt.recordings...).run(t, append([]string{"track", "--json", "-p", "backend"}, tt.args...)...)
			if got.code != 0 || got.stderr != tt.warnings {
				t.Fatalf("exit code = %d, stderr = %q, want 0 and %q", got.code, got.stderr, tt.warnings)
			}
			if diff := gocmp.Diff(decode(t, string(stored)), decode(t, got.stdout)); diff != "" {
				t.Errorf("document mismatch (-gh-pr-tools +porthole):\n%s", diff)
			}
		})
	}
}

var requestsLine = regexp.MustCompile(`\n *"  reviewRequests\(.*`)

// withoutRequests copies recordings that were made for a document. In the copy nobody asks
// whose review is asked for, because the table does not show that.
func withoutRequests(t *testing.T, recordings ...string) string {
	t.Helper()
	to, changed := t.TempDir(), 0
	for _, name := range recordings {
		files, err := filepath.Glob(filepath.Join("testdata", "recordings", name, "*.json"))
		if err != nil || len(files) == 0 {
			t.Fatalf("no recordings in %s: %v", name, err)
		}
		for _, file := range files {
			text, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			changed += len(requestsLine.FindAll(text, -1))
			writeFile(t, filepath.Join(to, name+"-"+filepath.Base(file)), requestsLine.ReplaceAllString(string(text), ""))
		}
	}
	check(t, "queries that ask for the requests", 1, changed)
	return to
}

func TestTheTrackTableMatchesGhPrTools(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		file       string
		recordings []string
		warnings   string
		args       []string
	}{
		"the open PRs":       {"track.txt", []string{"track-open"}, openWarnings, []string{"-L", "4"}},
		"named, --long":      {"track-named.txt", []string{"track-named", "track-named-sizes"}, noTicketPR + namedWarnings, append([]string{"--long"}, namedInTrack...)},
		"everything shorter": {"track-short.txt", []string{"track-named", "track-named-sizes"}, noTicketPR + namedWarnings, append([]string{"-l", "-s", "-S"}, namedInTrack...)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newMachine(t, siteConfig)
			m.http, m.now = replay.New(t, withoutRequests(t, tt.recordings...)), tableTime
			table := runTableOf(t, m, "track", true, tt.warnings, tt.args...)
			// gh-pr-tools prints "null" for a deleted author here, with the spaces for an empty
			// cell after it, and "ghost" in its document. Porthole has "ghost" in both.
			table = strings.Replace(table, "\x1b[36mghost\x1b[0m", "\x1b[36mnull\x1b[0m     ", 1)
			checkLegacyTable(t, tt.file, table)
		})
	}
}

// trackGitHub is a fake GitHub for track. It has every PR, apart from those that the test
// takes away.
type trackGitHub struct {
	open    int                 // how many PRs are open, which are 1, 2 and so on
	tickets map[string][]string // the titles of the PRs that a search for a key finds, from PR 701 on
	absent  []string            // numbers of PRs that are not there
	errors  map[string]string   // errors beside the data, by the name of the query
	outages []string            // the names of the queries that fail
	renamed string              // the new name of the repo, or empty
	lost    bool                // every PR that is asked for by number is null
	// hiddenTeam says that every PR asks a team for a review that the token cannot read.
	hiddenTeam bool

	mu   sync.Mutex
	sent []string // what was asked for
}

var (
	askedPR     = regexp.MustCompile(`pr(\d+): pullRequest\(number: (\d+)\)`)
	askedSearch = regexp.MustCompile(`(t\d+): search\(.*?\$(search\d+)`)
)

func (g *trackGitHub) RoundTrip(req *http.Request) (*http.Response, error) {
	var query struct {
		Name      string         `json:"operationName"`
		Query     string         `json:"query"`
		Variables map[string]any `json:"variables"`
	}
	if err := json.UnmarshalRead(req.Body, &query); err != nil {
		return nil, err
	}
	req.Body = http.NoBody
	g.mu.Lock()
	defer g.mu.Unlock()
	pr := func(number string) string {
		return strings.Replace(titledPR(number, "Title of "+number), "{", `{"state": "OPEN", `, 1)
	}
	repo := cmp.Or(g.renamed, "yourorg/backend")
	var answer string
	var errs []string
	if g.hiddenTeam && strings.Contains(query.Query, "reviewRequests") {
		for _, path := range map[string][]string{"OpenPRs": {`"pullRequests", "nodes", 0`}, "PRsByNumber": {`"pr8"`}}[query.Name] {
			errs = append(errs, `{"type": "FORBIDDEN", "path": ["repository", `+path+`, "reviewRequests", "nodes", 0, "requestedReviewer"], "message": "No access to the team"}`)
		}
	}
	switch query.Name {
	case "Viewer":
		g.sent = append(g.sent, "viewer")
		answer = `{"data": {"viewer": {"login": "your-login"}}`
	case "OpenPRs":
		first, _ := query.Variables["first"].(float64)
		after, _ := query.Variables["after"].(string)
		g.sent = append(g.sent, fmt.Sprintf("%.0f open after %q", first, after))
		from, _ := strconv.Atoi(after)
		to := min(from+int(first), g.open)
		var prs []string
		for number := from + 1; number <= to; number++ {
			prs = append(prs, pr(strconv.Itoa(number)))
		}
		answer = fmt.Sprintf(`{"data": {"viewer": {"login": "your-login"}, "repository": {"nameWithOwner": "%s",
			"pullRequests": {"pageInfo": {"hasNextPage": %v, "endCursor": "%d"}, "nodes": [%s]}}}`, repo, to < g.open, to, strings.Join(prs, ", "))
	case "PRsOfTickets":
		answer = `{"data": {"repository": {"nameWithOwner": "` + repo + `"}`
		for _, m := range askedSearch.FindAllStringSubmatch(query.Query, -1) {
			search, _ := query.Variables[m[2]].(string)
			g.sent = append(g.sent, search)
			var found []string
			for i, title := range g.tickets[search[strings.LastIndex(search, " ")+1:]] {
				found = append(found, fmt.Sprintf(`{"number": %d, "title": "%s", "headRefName": "a-branch"}`, 701+i, title))
			}
			slices.Reverse(found) // GitHub gives the best match first and not the oldest
			answer += fmt.Sprintf(`, "%s": {"issueCount": %d, "nodes": [%s]}`, m[1], len(found), strings.Join(found[:min(len(found), 100)], ", "))
		}
		answer += "}"
	default:
		details := map[string]string{"ReviewThreads": noThreads, "Checks": passes, "SizeAndMerge": mergeable}[query.Name]
		var numbers, fields []string
		for _, m := range askedPR.FindAllStringSubmatch(query.Query, -1) {
			numbers = append(numbers, m[2])
			of := details
			if query.Name == "PRsByNumber" {
				of = pr(m[2])
			}
			if g.lost && query.Name == "PRsByNumber" {
				of = "null"
			}
			if slices.Contains(g.absent, m[2]) {
				of = "null"
				errs = append(errs, `{"type": "NOT_FOUND", "path": ["repository", "pr`+m[1]+`"], "message": "Could not resolve"}`)
			}
			fields = append(fields, `"pr`+m[1]+`": `+of)
		}
		if query.Name == "PRsByNumber" {
			g.sent = append(g.sent, strings.Join(numbers, " "))
		}
		answer = `{"data": {"repository": {` + strings.Join(fields, ", ") + "}"
		if strings.Contains(query.Query, "current: repository") {
			answer += `, "current": {"nameWithOwner": "` + repo + `"}`
		}
		answer += "}"
	}
	if text := g.errors[query.Name]; text != "" {
		errs = append(errs, text)
	}
	if len(errs) > 0 {
		answer += `, "errors": [` + strings.Join(errs, ", ") + "]"
	}
	if answer += "}"; slices.Contains(g.outages, query.Name) {
		answer = ""
	}
	return (&inTurn{answer}).RoundTrip(req)
}

// trackMachine is a machine with this GitHub. track is the list of the profile, such as
// "12, PROJ-34".
func trackMachine(t *testing.T, github *trackGitHub, track string) *machine {
	t.Helper()
	m := newMachine(t, "github: {token: fake-config-token}\nprofiles: {backend: {repo: yourorg/backend, username: your-login, jira_prefix: PROJ, track: ["+track+"]}}\n")
	m.http = github
	return m
}

// trackedBy runs track and returns the PRs in the document, in their order.
func trackedBy(t *testing.T, m *machine, warnings string, args ...string) string {
	t.Helper()
	got := m.run(t, append([]string{"track", "--json", "-p", "backend"}, args...)...)
	if got.code != 0 || got.stderr != warnings {
		t.Fatalf("got %+v, want success and the warnings %q", got, warnings)
	}
	var document struct {
		PRs []struct {
			Number int `json:"number"`
		} `json:"prs"`
	}
	if err := json.Unmarshal([]byte(got.stdout), &document); err != nil {
		t.Fatal(err)
	}
	var numbers []string
	for _, pr := range document.PRs {
		numbers = append(numbers, strconv.Itoa(pr.Number))
	}
	return strings.Join(numbers, " ")
}

// Without arguments and lists, the list of the profile counts.
func TestWhatTrackFollows(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		profile string // its list
		args    []string
		want    string
	}{
		"nothing is named":                    {"", nil, "1 2 3"},
		"the list of the profile":             {`12, PROJ-34, "#9"`, nil, "12 701 702 9"},
		"arguments beat the profile":          {"12", []string{"7"}, "7"},
		"a list file beats the profile":       {"12", []string{"--list", "release.txt"}, "31 30"},
		"an empty list file is an empty list": {"12", []string{"--list", "empty.txt"}, ""},
		"a list between arguments":            {"", []string{"8", "--list", "release.txt", "7"}, "8 31 30 7"},
		"two lists":                           {"", []string{"-f", "release.txt", "8", "--list=more.txt"}, "31 30 8 9"},
		"the same PR twice":                   {"", []string{"8", "#8", "702", "PROJ-34", "proj-34", "8"}, "8 702 701"},
		"a link and a link to a ticket":       {"", []string{"https://github.com/YourOrg/backend/pull/8/files#r1", "https://yourorg.atlassian.net/browse/PROJ-34"}, "8 701 702"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := trackMachine(t, &trackGitHub{open: 3, tickets: map[string][]string{"PROJ-34": {"PROJ-34: One", "Two for proj-34", "Fix 34 of PROJ"}}}, tt.profile)
			writeFile(t, filepath.Join(m.dir, "release.txt"), "# Release 42\n31\n30\n31\n")
			writeFile(t, filepath.Join(m.dir, "more.txt"), "9")
			writeFile(t, filepath.Join(m.dir, "empty.txt"), "# nothing yet\n")
			check(t, "PRs", tt.want, trackedBy(t, m, "", tt.args...))
		})
	}
}

// A negative number would make GitHub refuse the whole query, so it must not be sent.
func TestTrackLeavesOutWhatIsNotValid(t *testing.T) {
	t.Parallel()
	const invalid = " has no valid PR number, which is from 1 to 2147483647 and has no zeros in front. It is left out\n"
	warnings := map[string]string{
		"-5":         `"-5"` + invalid,
		"0":          `"0"` + invalid,
		"#0160":      `"#0160"` + invalid,
		"2147483648": `"2147483648"` + invalid,
		"https://github.com/yourorg/backend/pull/0160/files": `"https://github.com/yourorg/backend/pull/0160/files"` + invalid,
		"release":  `"release" is not a PR number, a PR link or a Jira ticket. It is left out` + "\n",
		"OTHER-12": "OTHER-12 is no ticket of PROJ, which is the jira_prefix of the profile. It is left out\n",
		"https://github.com/yourorg/web/pull/8?token=fake": "https://github.com/yourorg/web/pull/8 is a PR of yourorg/web, and the repo of the profile is yourorg/backend. It is left out\n",
	}
	entries := slices.Sorted(maps.Keys(warnings))
	var want strings.Builder
	for _, entry := range entries {
		want.WriteString("prt: warning: " + warnings[entry])
	}
	github := &trackGitHub{}
	m := trackMachine(t, github, "")
	check(t, "PRs of the arguments", "8 9", trackedBy(t, m, want.String(), slices.Concat([]string{"--", "8"}, entries, []string{"9"})...))
	writeFile(t, filepath.Join(m.dir, "release.txt"), "8\n"+strings.Join(entries, "\n")+"\n9\n")
	check(t, "PRs of a list", "8 9", trackedBy(t, m, want.String(), "--list", "release.txt"))
	check(t, "requests", []string{"8 9", "viewer", "8 9", "viewer"}, github.sent)
}

func TestTrackGoesOnWithoutAPRThatIsNotThere(t *testing.T) {
	t.Parallel()
	m := trackMachine(t, &trackGitHub{absent: []string{"9"}}, "")
	table := cellsOf(runTableOf(t, m, "track", false, "prt: warning: there is no PR #9 in yourorg/backend\n", "-s", "8", "9", "7"))
	var shown []string
	for _, row := range table {
		shown = append(shown, row[0]+" "+row[1])
	}
	check(t, "rows", []string{"TITLE PR", "Title of 8 #8", "Title of 7 #7"}, shown)
}

// The document only has the PRs of a ticket that are in its own list. The search can know one
// that is gone.
func TestTheTicketsInTheDocumentOfTrack(t *testing.T) {
	t.Parallel()
	m := trackMachine(t, &trackGitHub{absent: []string{"701"}, tickets: map[string][]string{"PROJ-34": {"PROJ-34: One", "PROJ-34: Two"}}}, "")
	got := m.run(t, "track", "--json", "-p", "backend", "PROJ-9", "PROJ-34", "proj-9")
	want := `"tickets":[{"key":"PROJ-9","url":null,"status":null,"prs":[]},{"key":"PROJ-34","url":null,"status":null,"prs":[702]}]}` + "\n"
	if got.code != 0 || got.stderr != "prt: warning: there is no PR #701 in yourorg/backend\n" || !strings.HasSuffix(got.stdout, want) {
		t.Errorf("got %+v, want the tickets %s", got, want)
	}
}

// A list can have nothing to show for a while, so that is no mistake, whatever the arguments.
func TestTrackWithAListThatShowsNothing(t *testing.T) {
	t.Parallel()
	m := trackMachine(t, &trackGitHub{absent: []string{"8", "9"}}, "")
	writeFile(t, filepath.Join(m.dir, "release.txt"), "9\n")
	writeFile(t, filepath.Join(m.dir, "empty.txt"), "")
	const gone = "prt: warning: there is no PR #%s in yourorg/backend\n"
	check(t, "PRs", "", trackedBy(t, m, fmt.Sprintf(gone+gone, "8", "9"), "8", "--list", "release.txt"))
	check(t, "PRs without any that is valid", "", trackedBy(t, m, `prt: warning: "release" is not a PR number, a PR link or a Jira ticket. It is left out`+"\n", "release", "--list", "empty.txt"))
}

func TestTrackSaysWhenATicketHasTooManyPRs(t *testing.T) {
	t.Parallel()
	m := trackMachine(t, &trackGitHub{tickets: map[string][]string{"PROJ-34": slices.Repeat([]string{"PROJ-34"}, 101)}}, "")
	prs := trackedBy(t, m, "prt: warning: GitHub finds more than 100 PRs for PROJ-34. Only 100 are looked at, so some may be missing\n", "PROJ-34")
	check(t, "number of PRs", 100, len(strings.Fields(prs)))

	// The PR that names the ticket is the one that GitHub did not return.
	titles := slices.Repeat([]string{"Fix 34 of PROJ"}, 101)
	titles[0] = "PROJ-34"
	m = trackMachine(t, &trackGitHub{tickets: map[string][]string{"PROJ-34": titles}}, "")
	const unsure = "prt: warning: GitHub finds more than 100 PRs for PROJ-34. Only 100 are looked at, and none of them names it, so its PRs may be missing\n"
	check(t, "PRs", "", trackedBy(t, m, unsure, "PROJ-34"))
	runTableOf(t, m, "track", false, unsure, "PROJ-34")
}

func TestTheLimitOfTrack(t *testing.T) {
	t.Parallel()
	more := func(limit int) string {
		return strings.ReplaceAll(openWarnings, "4", strconv.Itoa(limit))
	}
	for name, tt := range map[string]struct {
		open     int
		args     []string
		count    int
		warnings string
		requests []string
	}{
		"the default":          {51, nil, 50, more(50), []string{`50 open after ""`}},
		"as many as there are": {50, nil, 50, "", []string{`50 open after ""`}},
		"more than one page":   {240, []string{"--limit", "230"}, 230, more(230), []string{`100 open after ""`, `100 open after "100"`, `30 open after "200"`}},
		"more than there are":  {130, []string{"-L500"}, 130, "", []string{`100 open after ""`, `100 open after "100"`}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			github := &trackGitHub{open: tt.open}
			prs := strings.Fields(trackedBy(t, trackMachine(t, github, ""), tt.warnings, tt.args...))
			check(t, "number of PRs", tt.count, len(prs))
			check(t, "last PR", strconv.Itoa(tt.count), prs[len(prs)-1])
			check(t, "requests", tt.requests, github.sent)
		})
	}
}

// What GitHub could not tell must not look like a PR that is not there, or like a row that
// is right.
func TestTrackSaysWhatGitHubDidNotReturn(t *testing.T) {
	t.Parallel()
	m := newMachine(t, todoConfig)
	cut := strings.Replace(titledPR("8", "Title of 8"), `"hasNextPage": false`, `"hasNextPage": true`, 1)
	m.http = &inTurn{
		strings.Replace(strings.TrimSuffix(ofPRs("7", "null", "8", cut, "9", "null"), "}"), `{"data": {`, `{"data": {"current": {"nameWithOwner": "yourorg/backend"}, `, 1) + `, "errors": [
			{"type": "INTERNAL", "path": ["repository", "pr7"], "message": "Something went wrong"},
			{"path": ["repository", "pr8", "reviews", "nodes", 0], "message": "Too slow"}]}`,
		ofPRs("8", noThreads), ofPRs("8", passes),
	}
	table := runTableOf(t, m, "track", false, `prt: warning: GitHub did not return #7, #9: Something went wrong
prt: warning: a row may be wrong, because GitHub did not return everything about #8: Too slow
prt: warning: only the first 100 reviews of a PR are looked at, and these have more: #8. Their approvals may be wrong
`, "-s", "7", "8", "9")
	check(t, "number of lines", 2, strings.Count(table, "\n"))
}

func TestTrackErrors(t *testing.T) {
	t.Parallel()
	const gone = `{"type": "NOT_FOUND", "path": ["repository"], "message": "Could not resolve to a Repository"}`
	for name, tt := range map[string]struct {
		github *trackGitHub
		args   []string
		want   string // the end of stderr
	}{
		"nothing valid":                {nil, []string{"release", "0"}, "prt: there is no PR or ticket to show\n"},
		"none of the PRs is there":     {&trackGitHub{absent: []string{"8", "9"}}, []string{"8", "9"}, "prt: there is no PR to show\n"},
		"a list without a name":        {nil, []string{"--list="}, "needs the path of a file\n"},
		"the open PRs fail":            {&trackGitHub{outages: []string{"OpenPRs"}}, nil, "prt: find the open PRs: GitHub answered with 502 Bad Gateway\n"},
		"only some of the open PRs":    {&trackGitHub{open: 2, errors: map[string]string{"OpenPRs": `{"message": "Too slow"}`}}, nil, "prt: find the open PRs: GitHub did not return every PR: Too slow\n"},
		"the PRs fail":                 {&trackGitHub{outages: []string{"PRsByNumber"}}, []string{"8"}, "prt: get the PRs: GitHub answered with 502 Bad Gateway\n"},
		"the tickets fail":             {&trackGitHub{outages: []string{"PRsOfTickets"}}, []string{"PROJ-1", "8", "PROJ-2"}, "prt: find the PRs of PROJ-1, PROJ-2: GitHub answered with 502 Bad Gateway\n"},
		"only some PRs of the tickets": {&trackGitHub{errors: map[string]string{"PRsOfTickets": `{"path": ["t0"], "message": "Too slow"}`}}, []string{"PROJ-1"}, "prt: find the PRs of PROJ-1: GitHub did not return every PR: Too slow\n"},
		"the limit is zero":            {nil, []string{"--limit", "0"}, "use a number from 1 on, without zeros in front\n"},
		"the limit is negative":        {nil, []string{"--limit=-5"}, "use a number from 1 on, without zeros in front\n"},
		"the limit has zeros":          {nil, []string{"-L", "010"}, "use a number from 1 on, without zeros in front\n"},
		"the limit is too large":       {nil, []string{"-L", "99999999999999999999"}, "use a number from 1 on, without zeros in front\n"},
		"an interval without a unit":   {&trackGitHub{absent: []string{"1154"}}, []string{"--watch", "1154"}, "prt: there is no PR to show\n"},
		"a flag that only others have": {nil, []string{"--include-drafts"}, "prt: unknown flag: --include-drafts\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := trackMachine(t, tt.github, "")
			if tt.github == nil {
				m.http = nil // refuses every request
			}
			got := m.run(t, append([]string{"track", "-p", "backend"}, tt.args...)...)
			if got.code != 1 || got.stdout != "" || !strings.HasSuffix(got.stderr, tt.want) {
				t.Errorf("got %+v, want exit code 1, no stdout and %q", got, tt.want)
			}
		})
	}
	for name, tt := range map[string]struct{ answer, want string }{
		"no such repo":       {`{"data": {"repository": null}, "errors": [` + gone + `]}`, "GitHub has no repo yourorg/backend, or "},
		"a repo that failed": {`{"data": {"repository": null}, "errors": [{"path": ["repository"], "message": "Too slow"}]}`, "GitHub did not return the repo yourorg/backend: Too slow"},
	} {
		for what, args := range map[string][]string{"open": nil, "tickets": {"PROJ-1"}, "named": {"8"}} {
			t.Run(name+" "+what, func(t *testing.T) {
				t.Parallel()
				m := trackMachine(t, nil, "")
				m.http = &inTurn{tt.answer}
				got := m.run(t, append([]string{"track", "-p", "backend"}, args...)...)
				if got.code != 1 || got.stdout != "" || !strings.Contains(got.stderr, tt.want) {
					t.Errorf("got %+v, want exit code 1, no stdout and %q", got, tt.want)
				}
			})
		}
	}
}

// The rest of the error is in the words of the system.
func TestTrackNamesTheListThatItCannotRead(t *testing.T) {
	t.Parallel()
	m := trackMachine(t, nil, "")
	m.http = nil
	for _, path := range []string{"release.txt", "."} { // the second is a directory
		got := m.run(t, "track", "-p", "backend", "8", "--list", path)
		if want := "prt: read the list " + path + ": "; got.code != 1 || got.stdout != "" || !strings.HasPrefix(got.stderr, want) || strings.Contains(got.stderr, m.dir) {
			t.Errorf("got %+v, want exit code 1 and only %q with the reason", got, want)
		}
	}
}

// GitHub still answers for the old name, and its links have the new one.
func TestTrackSaysThatTheRepoHasANewName(t *testing.T) {
	t.Parallel()
	for name, args := range map[string][]string{"open": nil, "tickets": {"PROJ-1"}, "named": {"8"}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := trackMachine(t, &trackGitHub{open: 1, renamed: "yourorg/server"}, "")
			got := m.run(t, append([]string{"track", "-p", "backend"}, args...)...)
			if got.code != 1 || got.stdout != "" || !strings.HasSuffix(got.stderr, "the repo yourorg/backend is now yourorg/server. Change it in the config file\n") {
				t.Errorf("got %+v, want exit code 1, no stdout and the new name", got)
			}
		})
	}
}

// The table does not show whose review is asked for, so a team that the token cannot read must
// not matter there.
func TestTheTrackTableDoesNotAskForReviewRequests(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		args        []string
		code        int // of --json
		title, json string
	}{
		"open":  {nil, 1, "Title of 1", "prt: find the open PRs: GitHub did not return every PR: No access to the team\n"},
		"named": {[]string{"8"}, 0, "Title of 8", "prt: warning: a row may be wrong, because GitHub did not return everything about #8: No access to the team\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := trackMachine(t, &trackGitHub{open: 1, hiddenTeam: true}, "")
			if table := runTableOf(t, m, "track", false, "", tt.args...); !strings.Contains(table, tt.title) {
				t.Errorf("got the table %q, want %s", table, tt.title)
			}
			got := m.run(t, append([]string{"track", "--json", "-p", "backend"}, tt.args...)...)
			if got.code != tt.code || got.stderr != tt.json {
				t.Errorf("--json: got %+v, want exit code %d and %q", got, tt.code, tt.json)
			}
		})
	}
}

// gh-pr-tools leaves these reviews out for a PR that is named. Porthole counts them on purpose,
// as for the PRs of todo and mine.
func TestTrackCountsTheReviewsOfDeletedAccountsForANamedPR(t *testing.T) {
	t.Parallel()
	// The newest commit of the PRs has the ID "".
	reviewed := func(number string, reviews ...string) string {
		return strings.Replace(titledPR(number, "Title of "+number), `"nodes": []}}`, `"nodes": [`+strings.Join(reviews, ", ")+`]}}`, 1)
	}
	const (
		oldApproval = `{"id": "review-1", "state": "APPROVED", "submittedAt": "2026-12-02T09:00:00Z", "author": null, "commit": {"oid": "older"}}`
		approval    = `{"id": "review-2", "state": "APPROVED", "submittedAt": "2026-12-02T09:00:00Z", "author": {"login": "bob"}, "commit": {"oid": ""}}`
		changes     = `{"id": "review-3", "state": "CHANGES_REQUESTED", "submittedAt": "2026-12-03T09:00:00Z", "author": null, "commit": {"oid": ""}}`
	)
	prs := strings.Replace(ofPRs("8", reviewed("8", oldApproval), "9", reviewed("9", approval, changes), "10", reviewed("10", approval)),
		`{"data": {`, `{"data": {"current": {"nameWithOwner": "yourorg/backend"}, `, 1)
	threads, checks := ofPRs("8", noThreads, "9", noThreads, "10", noThreads), ofPRs("8", passes, "9", passes, "10", passes)
	m := newMachine(t, todoConfig)

	m.http = &inTurn{prs, threads, checks}
	var status []string
	for _, row := range cellsOf(runTableOf(t, m, "track", false, "", "-s", "8", "9", "10")) {
		status = append(status, strings.Join(row[1:6], " | "))
	}
	check(t, "rows", []string{
		"PR | AUTHOR | STATE | STATUS | APPROVALS",
		"#8 | ann | Open | Approved (stale) | 1/1 (stale 1)",
		"#9 | ann | Open | Awaiting Approval | 1/1",
		"#10 | ann | Open | Approved | 1/1",
	}, status)

	m.http = &inTurn{prs, `{"data": {"viewer": {"login": "your-login"}}}`, threads, checks, ofPRs("8", mergeable, "9", mergeable, "10", mergeable)}
	got := m.run(t, "track", "--json", "-p", "backend", "8", "9", "10")
	var decisions []string
	for _, m := range regexp.MustCompile(`"decision":"(\w+)"`).FindAllStringSubmatch(got.stdout, -1) {
		decisions = append(decisions, m[1])
	}
	if got.code != 0 || got.stderr != "" {
		t.Errorf("got %+v, want success", got)
	}
	check(t, "decisions", []string{"approved_stale", "awaiting", "approved"}, decisions)
}

// A list can be empty, and so can a ticket, but this is not that.
func TestTrackFailsWhenGitHubReturnsNoneOfThePRs(t *testing.T) {
	t.Parallel()
	const limits = `{"path": ["repository"], "message": "Resource limits for this query exceeded"}`
	for name, tt := range map[string]struct {
		github *trackGitHub
		want   string
	}{
		"an outage": {&trackGitHub{outages: []string{"PRsByNumber"}}, "prt: get the PRs: GitHub answered with 502 Bad Gateway\n"},
		// GitHub answers with null for each of them.
		"an error about every PR": {&trackGitHub{lost: true, errors: map[string]string{"PRsByNumber": limits}}, "prt: get the PRs: GitHub did not return #701, #8: Resource limits for this query exceeded\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tt.github.tickets = map[string][]string{"PROJ-34": {"PROJ-34"}}
			m := trackMachine(t, tt.github, "PROJ-34, 8")
			writeFile(t, filepath.Join(m.dir, "release.txt"), "PROJ-34\n8\n")
			for _, args := range [][]string{nil, {"PROJ-34", "8"}, {"--list", "release.txt"}, {"--json", "--list", "release.txt"}} {
				if got := m.run(t, append([]string{"track", "-p", "backend"}, args...)...); got != (result{1, "", tt.want}) {
					t.Errorf("track %v: got %+v, want exit code 1 and %q", args, got, tt.want)
				}
			}
		})
	}
}

func TestTheHelpOfTrackSaysWhatIsACommentInAList(t *testing.T) {
	t.Parallel()
	if got := run(t, "prt", "track", "--help"); got.code != 0 || !strings.Contains(got.stdout, `"#12" is PR 12, and "# 12" is a comment`) {
		t.Errorf("got %+v, want the help with the rule for a #", got)
	}
}

func TestTrackJSONRefusesTheFlagsOfATable(t *testing.T) {
	t.Parallel()
	m := trackMachine(t, nil, "")
	m.http = nil
	got := m.run(t, "track", "--json", "-p", "backend", "-w", "-l", "-s", "-S", "8")
	if want := (result{1, "", "prt: --json cannot be combined with --long, --short-links, --short-labels, --watch\n"}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

// Only the document names the user, so only there it matters whose token it is.
func TestTrackWithATokenOfSomeoneElse(t *testing.T) {
	t.Parallel()
	m := trackMachine(t, &trackGitHub{open: 1}, "")
	path := m.env["PORTHOLE_CONFIG"]
	config, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, strings.Replace(string(config), "your-login", "ann", 1))
	for _, args := range [][]string{nil, {"8"}} {
		got := m.run(t, append([]string{"track", "--json", "-p", "backend"}, args...)...)
		if got.code != 1 || got.stdout != "" || !strings.Contains(got.stderr, "belongs to your-login, but the username of the profile is ann") {
			t.Errorf("track --json %v: got %+v, want an error about the username", args, got)
		}
		runTableOf(t, m, "track", false, "", args...)
	}
}

// "--watch 1154" asks for PR 1154, and "--watch 10m" for an interval.
func TestTrackWatch(t *testing.T) {
	t.Parallel()
	for args, want := range map[string]struct{ header, pr string }{
		"--watch 1154":     {"Every 5m: prt track --profile backend 1154 (Ctrl-C to stop)\n", "#1154"},
		"--watch 10m 1154": {"Every 10m: prt track --profile backend 1154 (Ctrl-C to stop)\n", "#1154"},
		"-w":               {"Every 5m: prt track --profile backend (Ctrl-C to stop)\n", "#1"},
		// The order is that of the PRs, so the header has to keep it.
		"--watch 12 --list release.txt 34": {"Every 5m: prt track --profile backend 12 --list release.txt 34 (Ctrl-C to stop)\n", "#34"},
		"-w -f l1 17000 -f l2":             {"Every 5m: prt track --profile backend --list l1 17000 --list l2 (Ctrl-C to stop)\n", "#17000"},
	} {
		t.Run(args, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				m := newMachine(t, watchConfig)
				m.http, m.terminal = &trackGitHub{open: 1}, cli.Terminal{StdoutIsTTY: true, StderrIsTTY: true}
				for _, list := range []string{"release.txt", "l1", "l2"} {
					writeFile(t, filepath.Join(m.dir, list), "")
				}
				w := startWatching(t, m, append([]string{"track", "-p", "backend"}, strings.Fields(args)...)...)
				if got := screen(t, w.output.String()); !strings.HasPrefix(got, want.header) || !strings.Contains(got, want.pr) {
					t.Errorf("the screen shows %q, want %q and %s", got, want.header, want.pr)
				}
				check(t, "exit code", 0, w.stop(t))
			})
		})
	}
}

// An editor can take a list away for a moment while it saves it.
func TestTrackWatchReadsTheListAgain(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		m := newMachine(t, watchConfig)
		m.http, m.terminal = &trackGitHub{}, cli.Terminal{StdoutIsTTY: true, StderrIsTTY: true}
		path := filepath.Join(m.dir, "release.txt")
		writeFile(t, path, "8\n")
		w := startWatching(t, m, "track", "-p", "backend", "--watch", "--list", "release.txt")
		shows := func(when, want, note string) {
			t.Helper()
			got := screen(t, w.output.String())
			if prs := strings.Join(regexp.MustCompile(`#\d+`).FindAllString(got, -1), " "); prs != want || !strings.Contains(got, note) {
				t.Errorf("%s the screen shows %q, want the PRs %s and %q", when, got, want, note)
			}
		}
		// A refresh that fails first waits a moment for a Ctrl-C.
		refresh := func() { w.after(5*time.Minute + time.Second) }
		shows("at first", "#8", "prt track --profile backend --list release.txt")
		writeFile(t, path, "9\n8\n")
		refresh()
		shows("after an edit", "#9 #8", "")
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		refresh()
		shows("without the file", "#9 #8", "prt: read the list release.txt: ")
		writeFile(t, path, "7\n")
		refresh()
		shows("when it is back", "#7", "")
		check(t, "exit code", 0, w.stop(t))
	})
}
