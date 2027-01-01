package cli_test

import (
	"encoding/json/v2"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/ek-hystax/porthole/internal/cli"
	"github.com/ek-hystax/porthole/internal/replay"
)

// mineMachine is a machine with recordings of mine, which are written by hand. In
// mine-all, "your-login" has opened PRs 301, 302, 303 and 305 and is assigned to PRs 304
// to 309, so PR 305 is in both searches. Of the failures it has those that gh-pr-tools goes
// on after: PR 306 is missing among the threads, and the second page of PR 307 fails.
func mineMachine(t *testing.T, config string, recordings ...string) *machine {
	t.Helper()
	m := newMachine(t, config)
	var dirs []string
	for _, name := range recordings {
		dirs = append(dirs, filepath.Join("testdata", "recordings", name))
	}
	m.http, m.now = replay.New(t, dirs...), tableTime
	return m
}

const mineWarnings = `prt: warning: GitHub did not return the review threads of #306: Could not resolve to a PullRequest with the number of 306.
prt: warning: some review threads may be missing or wrong, because GitHub did not return everything about #307: Something went wrong
`

// The stored document is what gh-pr-tools prints for the same answers of GitHub and Jira.
// testdata/legacy/SOURCE says where it comes from.
func TestMineJSONMatchesGhPrTools(t *testing.T) {
	t.Parallel()
	stored, err := os.ReadFile(filepath.Join("testdata", "legacy", "mine.json"))
	if err != nil {
		t.Fatal(err)
	}
	m := mineMachine(t, accountConfig, "mine-all", "mine-all-sizes", "mine-all-jira-titles")
	got := m.run(t, "mine", "--json", "-p", "backend", "--include-assigned", "--include-drafts")
	if got.code != 0 || got.stderr != mineWarnings {
		t.Fatalf("exit code = %d, stderr = %q, want 0 and %q", got.code, got.stderr, mineWarnings)
	}
	if diff := cmp.Diff(decode(t, string(stored)), decode(t, got.stdout)); diff != "" {
		t.Errorf("document mismatch (-gh-pr-tools +porthole):\n%s", diff)
	}
}

// mine-all has every PR that is assigned to the user, and mine only their own ones without
// the draft. A request that has no recording fails, so the first table also shows that
// nothing else is searched for.
func TestTheMineTableMatchesGhPrTools(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		file       string
		config     string
		recordings []string
		warnings   string
		args       []string
	}{
		"default":            {"mine.txt", siteConfig, []string{"mine", "mine-teams"}, "", nil},
		"--include-assigned": {"mine-all.txt", siteConfig, []string{"mine-all", "mine-teams"}, mineWarnings, []string{"--include-assigned", "--include-drafts"}},
		"everything shorter": {"mine-short.txt", siteConfig, []string{"mine-all", "mine-teams", "mine-all-sizes"}, mineWarnings, []string{"-a", "-d", "-l", "-s", "-S"}},
		"ticket statuses":    {"mine-statuses.txt", accountConfig, []string{"mine-all", "mine-teams", "mine-all-sizes", "mine-all-jira"}, mineWarnings, []string{"-a", "-d", "--long"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			checkLegacyTable(t, tt.file, runTableOf(t, mineMachine(t, tt.config, tt.recordings...), "mine", true, tt.warnings, tt.args...))
		})
	}
}

// Without a Jira site, gh-pr-tools prints two empty columns, and Porthole has none.
func TestTheMineTableWithoutAJiraSite(t *testing.T) {
	t.Parallel()
	for name, terminal := range map[string]bool{"mine-table.txt": false, "mine-table.colour.txt": true} {
		checkGolden(t, name, runTableOf(t, mineMachine(t, tableConfig, "mine-all", "mine-teams", "mine-all-sizes"), "mine", terminal, mineWarnings, "-a", "-d", "--long"))
	}
}

const (
	noThreads = `{"reviewThreads": {"pageInfo": {"hasNextPage": false}, "nodes": []}}`
	passes    = `{"headRefOid": "", "rollupCommits": {"nodes": [{"commit": {"statusCheckRollup": {"contexts": {"pageInfo": {"hasNextPage": false}, "nodes": [
		{"__typename": "StatusContext", "context": "deploy", "state": "SUCCESS", "createdAt": "2026-12-01T09:00:00Z"}]}}}}]}}`
	mergeable = `{"headRefOid": "", "changedFiles": 1, "additions": 2, "deletions": 3, "mergeable": "MERGEABLE", "mergeStateStatus": "CLEAN"}`
)

// ofPRs is what GitHub answers to a lookup for several PRs, which are numbers with answers.
func ofPRs(numbersAndAnswers ...string) string {
	var fields []string
	for i := 0; i < len(numbersAndAnswers); i += 2 {
		fields = append(fields, `"pr`+numbersAndAnswers[i]+`": `+numbersAndAnswers[i+1])
	}
	return `{"data": {"repository": {` + strings.Join(fields, ", ") + `}}}`
}

// The key in the document can come from the title, and in the table it cannot. Without a
// site there is no link, and the document still names the ticket.
func TestTheTicketsOfMine(t *testing.T) {
	t.Parallel()
	const link = `"https://yourorg.atlassian.net/browse/PROJ-31"`
	for name, tt := range map[string]struct{ config, title, branch, document, cell string }{
		"in the branch":                  {siteConfig, "A title", "proj-31-limits", `{"key":"PROJ-31","url":` + link + `,"status":null}`, "PROJ-31"},
		"in the title":                   {siteConfig, "PROJ-31: A title", "limits", `{"key":"PROJ-31","url":` + link + `,"status":null}`, "-"},
		"in both":                        {siteConfig, "PROJ-9: A title", "proj-31-limits", `{"key":"PROJ-31","url":` + link + `,"status":null}`, "PROJ-31"},
		"in neither":                     {siteConfig, "A title", "limits", `null`, "-"},
		"in the branch, without a site":  {tableConfig, "A title", "proj-31-limits", `{"key":"PROJ-31","url":null,"status":null}`, ""},
		"in the title, without any site": {tableConfig, "PROJ-31: A title", "limits", `{"key":"PROJ-31","url":null,"status":null}`, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			pr := strings.Replace(titledPR("401", tt.title), "{", `{"headRefName": "`+tt.branch+`", `, 1)
			m := newMachine(t, tt.config)
			m.http = &inTurn{searchAnswer(pr), ofPRs("401", noThreads), ofPRs("401", passes), ofPRs("401", mergeable)}
			got := m.run(t, "mine", "--json", "-p", "backend")
			if got.code != 0 || got.stderr != "" || !strings.Contains(got.stdout, `"jira":`+tt.document+`}]}`) {
				t.Errorf("got %+v, want the ticket %s", got, tt.document)
			}
			m.http = &inTurn{searchAnswer(pr), noTeams, ofPRs("401", noThreads), ofPRs("401", passes)}
			table := cellsOf(runTableOf(t, m, "mine", false, "", "-s"))
			cell := ""
			for i, title := range table[0] {
				if title == "JIRA" {
					cell = table[1][i]
				}
			}
			check(t, "the cell of the ticket", tt.cell, cell)
		})
	}
}

// What is not known must not look like a PR without checks or conflicts.
func TestMineSaysWhatIsNotKnown(t *testing.T) {
	t.Parallel()
	approved := strings.Replace(strings.Replace(titledPR("403", "Title of 403"), `"nodes": []}}`,
		`"nodes": [{"id": "review-1", "state": "APPROVED", "submittedAt": "2026-12-02T09:00:00Z", "author": {"login": "bob"}, "commit": {"oid": ""}}]}}`, 1),
		`"reviews": {"pageInfo": {"hasNextPage": false}`, `"reviews": {"pageInfo": {"hasNextPage": true}`, 1)
	search := strings.Replace(searchAnswer(titledPR("401", "Title of 401"), titledPR("402", "Title of 402"), approved), `"hasNextPage": false}, "nodes": [{"title"`, `"hasNextPage": true}, "nodes": [{"title"`, 1)
	moreChecks := strings.Replace(passes, `"hasNextPage": false`, `"hasNextPage": true`, 1)
	threads := ofPRs("401", "null", "402", noThreads, "403", noThreads)
	checks := ofPRs("401", "null", "402", passes, "403", moreChecks)
	sizes := ofPRs("401", mergeable, "402", "null", "403", mergeable)
	const (
		found = `prt: warning: more than 30 open PRs are yours. Only the 30 oldest are looked at, so newer ones may be missing
prt: warning: more than 30 open PRs are assigned to you. Only the 30 oldest are looked at, so newer ones may be missing
prt: warning: only the first 100 reviews of a PR are looked at, and these have more: #403. Their approvals may be wrong
`
		details = `prt: warning: GitHub did not return the review threads of #401
prt: warning: GitHub did not return the CI checks of #401
prt: warning: GitHub did not return the sizes and merge states of #402
prt: warning: only the first 100 checks of a PR are looked at, and these have more: #403. Their CI state may be wrong
`
		none = `prt: warning: the review threads are missing: GitHub answered with 502 Bad Gateway
prt: warning: the CI checks are missing: GitHub answered with 502 Bad Gateway
prt: warning: the sizes and merge states are missing: GitHub answered with 502 Bad Gateway
`
		teams = `prt: warning: your teams are not known: GitHub answered with 502 Bad Gateway
prt: warning: how many approvals are from your teams is not known, and the table has a ? for it
`
	)
	m := newMachine(t, todoConfig)
	m.now = tableTime

	document := func(answers ...string) (string, []string) {
		t.Helper()
		m.http = new(inTurn(answers))
		got := m.run(t, "mine", "--json", "-a", "-p", "backend")
		if got.code != 0 {
			t.Fatalf("got %+v, want success", got)
		}
		prs, _ := decode(t, got.stdout).(map[string]any)["prs"].([]any)
		var known []string
		for _, item := range prs {
			pr, _ := item.(map[string]any)
			known = append(known, fmt.Sprint(pr["threads"], " ", pr["ci"], " ", pr["mergeState"]))
		}
		return got.stderr, known
	}
	const pass, unknown = "map[failedJobs:[] state:pass]", "<nil> map[failedJobs:[] state:unknown] unknown"
	stderr, known := document(search, search, threads, checks, sizes)
	check(t, "warnings", found+details, stderr)
	check(t, "threads, ci and mergeState", []string{"<nil> map[failedJobs:[] state:unknown] clean", "[] " + pass + " unknown", "[] " + pass + " clean"}, known)
	stderr, known = document(search, search, "", "", "")
	check(t, "warnings without any details", found+none, stderr)
	check(t, "threads, ci and mergeState without any details", []string{unknown, unknown, unknown}, known)

	m.http = &inTurn{search, search, "", threads, checks, sizes}
	table := cellsOf(runTableOf(t, m, "mine", false, found+details+teams, "-a", "-l", "-s"))
	check(t, "table", [][]string{
		{"TITLE", "PR", "AUTHOR", "STATUS", "THREADS", "PENDING SINCE", "APPROVALS", "CI", "AGE", "SIZE", "MERGE"},
		{"Title of 401", "#401", "ann", "Awaiting Approval", "-", "4w ago", "0/1 (team 0)", "?", "4w ago", "1f +2/-3", "clean"},
		{"Title of 402", "#402", "ann", "Awaiting Approval", "-", "4w ago", "0/1 (team 0)", "pass", "4w ago", "?", "?"},
		{"Title of 403", "#403", "ann", "Approved", "-", "4w ago", "1/1 (team ?)", "pass", "4w ago", "1f +2/-3", "clean"},
	}, table)
}

// The document names each of them once, and no more than 20, as in gh-pr-tools.
func TestMineNamesTheFirstPendingReviewers(t *testing.T) {
	t.Parallel()
	var asked, want []string
	for i := range 25 {
		name := fmt.Sprintf("reviewer-%d", i)
		asked = append(asked, `{"requestedReviewer": {"login": "`+name+`"}}`, `{"requestedReviewer": {"login": "`+name+`"}}`)
		if i < 20 {
			want = append(want, `"`+name+`"`)
		}
	}
	pr := strings.Replace(titledPR("401", "Title of 401"), `{"requestedReviewer": {"login": "your-login"}}`, strings.Join(asked, ", "), 1)
	m := newMachine(t, todoConfig)
	m.http = &inTurn{searchAnswer(pr), ofPRs("401", noThreads), ofPRs("401", passes), ofPRs("401", mergeable)}
	got := m.run(t, "mine", "--json", "-p", "backend")
	if got.code != 0 || !strings.Contains(got.stdout, `"pendingReviewers":[`+strings.Join(want, ",")+`]`) {
		t.Errorf("got %+v, want the first 20 reviewers", got)
	}
}

// Teams that are not known are no news when nobody has approved anything.
func TestMineWithoutPRs(t *testing.T) {
	t.Parallel()
	m := newMachine(t, todoConfig)
	m.http = &inTurn{searchAnswer()}
	if got := m.run(t, "mine", "--json", "-p", "backend"); got.code != 0 || got.stderr != "" || !strings.HasSuffix(got.stdout, `"prs":[]}`+"\n") {
		t.Errorf("got %+v, want success and an empty list", got)
	}
	m.http = &inTurn{searchAnswer(), ""}
	if got := runTableOf(t, m, "mine", false, ""); strings.Count(got, "\n") != 1 {
		t.Errorf("got %q, want only the titles", got)
	}
}

func TestMineSaysWhenTheCacheCannotBeUsed(t *testing.T) {
	t.Parallel()
	m := newMachine(t, todoConfig)
	m.http = &inTurn{searchAnswer(), noTeams}
	m.env["XDG_CACHE_HOME"], m.env["LocalAppData"] = "", ""
	got := m.run(t, "mine", "-p", "backend")
	if want := "prt: warning: your teams are not cached, so every run asks GitHub for them: "; got.code != 0 || !strings.HasPrefix(got.stderr, want) {
		t.Errorf("got %+v, want success and a warning that starts with %q", got, want)
	}
}

// GitHub searches as the owner of the token, so the PRs would be those of someone else.
func TestMineErrors(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		answers inTurn
		args    []string
		want    string
	}{
		"a token of someone else": {
			inTurn{strings.Replace(searchAnswer(), `"login": "your-login"`, `"login": "ann"`, 1)},
			nil,
			"belongs to ann, but the username of the profile is your-login",
		},
		"the search fails":                   {inTurn{""}, nil, "find the open PRs that are yours: GitHub answered with 502 Bad Gateway"},
		"an argument":                        {nil, []string{"123"}, "123"},
		"--json with flags for a table":      {nil, []string{"-w", "-S", "-s", "-l"}, "--json cannot be combined with --long, --short-links, --short-labels, --watch"},
		"--json with an interval of its own": {nil, []string{"--watch", "5m"}, "--json cannot be combined with --watch"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newMachine(t, todoConfig)
			m.http = &tt.answers
			got := m.run(t, append([]string{"mine", "--json", "-p", "backend"}, tt.args...)...)
			if got.code != 1 || got.stdout != "" || !strings.Contains(got.stderr, tt.want) {
				t.Errorf("got %+v, want exit code 1, no stdout and %q", got, tt.want)
			}
		})
	}
}

// searchesOf runs mine, and answers each search with no PRs, or with an outage when it has
// the text in failing.
func searchesOf(t *testing.T, failing string, args ...string) (result, []string) {
	t.Helper()
	var lock sync.Mutex
	var searches []string
	m := newMachine(t, todoConfig)
	m.http = roundTrip(func(req *http.Request) (*http.Response, error) {
		var body struct{ Variables struct{ Search string } }
		if err := json.UnmarshalRead(req.Body, &body, json.MatchCaseInsensitiveNames(true)); err != nil {
			return nil, err
		}
		search := body.Variables.Search
		lock.Lock()
		searches = append(searches, search)
		lock.Unlock()
		answer := inTurn{searchAnswer()}
		if failing != "" && strings.Contains(search, failing) {
			answer = inTurn{""}
		}
		req.Body = http.NoBody
		return answer.RoundTrip(req)
	})
	got := m.run(t, append([]string{"mine", "--json", "-p", "backend"}, args...)...)
	slices.Sort(searches) // two of them run at the same time
	return got, searches
}

// GitHub leaves the drafts out, so only the text of a search shows a mistake.
func TestTheSearchesOfMine(t *testing.T) {
	t.Parallel()
	const all, noDrafts = " is:open sort:created-asc repo:yourorg/backend type:pr", " is:open -is:draft sort:created-asc repo:yourorg/backend type:pr"
	for name, tt := range map[string]struct{ args, want []string }{
		"no flags":           {nil, []string{"author:@me" + noDrafts}},
		"--include-assigned": {[]string{"--include-assigned"}, []string{"assignee:@me" + noDrafts, "author:@me" + noDrafts}},
		"--include-drafts":   {[]string{"--include-drafts"}, []string{"author:@me" + all}},
		"both":               {[]string{"-a", "-d"}, []string{"assignee:@me" + all, "author:@me" + all}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, searches := searchesOf(t, "", tt.args...)
			if got.code != 0 || got.stderr != "" {
				t.Fatalf("got %+v, want success", got)
			}
			check(t, "searches", tt.want, searches)
		})
	}
}

// Without --include-assigned, the command can still work when the second search does not.
func TestMineNamesTheSearchThatFails(t *testing.T) {
	t.Parallel()
	for failing, whose := range map[string]string{"author:@me": "yours", "assignee:@me": "assigned to you"} {
		t.Run(failing, func(t *testing.T) {
			t.Parallel()
			got, _ := searchesOf(t, failing, "-a")
			if want := (result{1, "", "prt: find the open PRs that are " + whose + ": GitHub answered with 502 Bad Gateway\n"}); got != want {
				t.Errorf("got %+v, want %+v", got, want)
			}
		})
	}
}

func TestMineWatchRefreshesTheTable(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		m := newMachine(t, watchConfig)
		m.terminal = cli.Terminal{StdoutIsTTY: true, StderrIsTTY: true}
		var answers inTurn
		for _, title := range []string{"First", "Second"} {
			answers = append(answers, searchAnswer(titledPR("401", title)), noTeams, ofPRs("401", noThreads), ofPRs("401", passes))
		}
		m.http = &answers
		w := startWatching(t, m, "mine", "-w", "10m", "-p", "backend")
		for _, title := range []string{"First", "Second"} {
			got := screen(t, w.output.String())
			if !strings.HasPrefix(got, "Every 10m: prt mine --profile backend (Ctrl-C to stop)\n") || !strings.Contains(got, title) || strings.Count(got, "#401") != 1 {
				t.Errorf("the screen shows %q, want one table with %s", got, title)
			}
			if title == "First" {
				w.after(10 * time.Minute)
			}
		}
		if code := w.stop(t); code != 0 {
			t.Errorf("exit code = %d, want 0", code)
		}
	})
}
