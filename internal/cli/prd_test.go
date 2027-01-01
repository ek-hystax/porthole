package cli_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ek-hystax/porthole/internal/cli"
)

// telegram has the same people as prd.sh in testdata/legacy. That one writes the logins as
// GitHub does, because gh-pr-tools tells upper and lower case apart.
const telegram = "telegram_handles: {BOB: bob_tg, cid: cid_tg, Fay: fay_tg}\n"

// prdMachine is a machine with recordings of prd, which are written by hand. PR 501 has every
// kind of reviewer, two stale approvals and a request to a team. PR 502 has only approvals,
// PR 503 has only stale ones, and nobody has reviewed PR 504.
func prdMachine(t *testing.T, config string, recordings ...string) *machine {
	t.Helper()
	return mineMachine(t, config, recordings...)
}

// The stored texts are what gh-pr-tools prints for the same answers of GitHub and Jira.
// prd.sh in testdata/legacy makes them. A key in lower case is the one argument that the old
// tool takes for a branch.
func TestPrdMatchesGhPrTools(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		file       string
		config     string
		recordings []string
		arg        string
		links      []string // what Porthole makes a link, and gh-pr-tools prints bare
	}{
		"every kind of reviewer": {"prd.txt", telegram + accountConfig, []string{"prd", "mine-teams", "prd-jira"}, "501", []string{"https://github.com/yourorg/backend/pull/501", "https://yourorg.atlassian.net/browse/PROJ-51"}},
		"a ticket":               {"prd.txt", telegram + accountConfig, []string{"prd-ticket", "prd", "mine-teams", "prd-jira"}, "PROJ-51", []string{"https://github.com/yourorg/backend/pull/501", "https://yourorg.atlassian.net/browse/PROJ-51"}},
		"a ticket in lower case": {"prd.txt", telegram + accountConfig, []string{"prd-ticket", "prd", "mine-teams", "prd-jira"}, "proj-51", []string{"https://github.com/yourorg/backend/pull/501", "https://yourorg.atlassian.net/browse/PROJ-51"}},
		"a link to a ticket":     {"prd.txt", telegram + accountConfig, []string{"prd-ticket", "prd", "mine-teams", "prd-jira"}, "https://yourorg.atlassian.net/browse/PROJ-51#comment-7", []string{"https://github.com/yourorg/backend/pull/501", "https://yourorg.atlassian.net/browse/PROJ-51"}},
		"a link to a PR":         {"prd.txt", telegram + accountConfig, []string{"prd", "mine-teams", "prd-jira"}, "https://github.com/yourorg/backend/pull/501/files#diff-7", []string{"https://github.com/yourorg/backend/pull/501", "https://yourorg.atlassian.net/browse/PROJ-51"}},
		"a branch":               {"prd.txt", telegram + accountConfig, []string{"prd-branch", "prd", "mine-teams", "prd-jira"}, "exports", []string{"https://github.com/yourorg/backend/pull/501", "https://yourorg.atlassian.net/browse/PROJ-51"}},
		"only approvals":         {"prd-approved.txt", telegram + siteConfig, []string{"prd-approved", "mine-teams"}, "502", []string{"https://github.com/yourorg/backend/pull/502"}},
		"only stale approvals":   {"prd-stale.txt", telegram + siteConfig, []string{"prd-stale", "mine-teams"}, "503", []string{"https://github.com/yourorg/backend/pull/503", "https://yourorg.atlassian.net/browse/PROJ-52"}},
		"no reviews":             {"prd-nobody.txt", telegram + siteConfig, []string{"prd-nobody"}, "504", []string{"https://github.com/yourorg/backend/pull/504", "https://yourorg.atlassian.net/browse/PROJ-53"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := runTableOf(t, prdMachine(t, tt.config, tt.recordings...), "prd", true, "", tt.arg)
			for _, url := range tt.links {
				got = withoutLink(t, got, url, url)
			}
			checkLegacyTable(t, tt.file, got)
		})
	}
}

// withoutLink takes the link to an address off a text, once. shown is the text with its
// colours. A link that goes elsewhere or has another text stays, so that the comparison with
// the old tool finds it.
func withoutLink(t *testing.T, text, shown, url string) string {
	t.Helper()
	link := "\x1b]8;;" + url + "\x1b\\" + shown + "\x1b]8;;\x1b\\"
	if strings.Count(text, link) != 1 {
		t.Errorf("%q does not have one link to %s with the text %q", text, url, shown)
	}
	return strings.Replace(text, link, shown, 1)
}

func TestPrdLinksThePRAndTheTicket(t *testing.T) {
	t.Parallel()
	const pr, ticket = "https://github.com/yourorg/backend/pull/504", "https://yourorg.atlassian.net/browse/PROJ-53"
	run := func(terminal bool) string {
		return runTableOf(t, prdMachine(t, telegram+siteConfig, "prd-nobody"), "prd", terminal, "", "504")
	}
	linked := run(true)
	if rest := withoutLink(t, withoutLink(t, linked, pr, pr), ticket, ticket); strings.Contains(rest, "\x1b]8;") {
		t.Errorf("%q has another link", linked)
	}
	if piped := run(false); strings.Contains(piped, "\x1b") || !strings.Contains(piped, "\nPR: "+pr+"\nJira: "+ticket+"\n") {
		t.Errorf("the piped text is %q, want both addresses without codes", piped)
	}
}

// Without a Jira site there is no line for the ticket, as the tables have no columns for it.
func TestPrdWithoutAJiraSite(t *testing.T) {
	t.Parallel()
	for name, terminal := range map[string]bool{"prd.txt": false, "prd.colour.txt": true} {
		got := runTableOf(t, prdMachine(t, telegram+tableConfig, "prd", "mine-teams"), "prd", terminal, "", "501")
		if !terminal && strings.Contains(got, "\x1b") {
			t.Errorf("the piped text has escape codes: %q", got)
		}
		checkGolden(t, name, got)
	}
}

// pick runs prd on a terminal, where the user types an answer.
func pick(t *testing.T, m *machine, typed string, args ...string) result {
	t.Helper()
	m.terminal = cli.Terminal{StdinIsTTY: true, StderrIsTTY: true}
	var stdout, stderr bytes.Buffer
	app := m.app(t, &stdout, &stderr)
	app.Stdin = strings.NewReader(typed)
	code := app.Run(t.Context(), append([]string{"prt", "prd", "-p", "backend"}, args...))
	return result{code, stdout.String(), stderr.String()}
}

const (
	twoOfTheTicket = `prt: 2 open PRs have the ticket PROJ-51 in their title:
  #501  PROJ-51: Limit the exports
  #506  PROJ-51-UI. Show the limit of the exports
`
	twoOfTheBranch = `prt: 2 open PRs are from a branch named "exports":
  #501  PROJ-51: Limit the exports
  #507  Exports of a fork
`
	question = "Which one? Type its number: "
)

func TestPrdAsksWhichPRIsMeant(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct{ recording, arg, typed, stderr string }{
		"a ticket":         {"prd-tickets", "PROJ-51", "501\n", twoOfTheTicket + question},
		"a branch":         {"prd-branches", "exports", "#501\r\n", twoOfTheBranch + question},
		"no end of a line": {"prd-branches", "exports", " 501", twoOfTheBranch + question},
		// 505 is not in the list, because its title only has a longer key.
		"a wrong answer first": {"prd-tickets", "PROJ-51", "505\n\n1\n501\n", twoOfTheTicket + question + strings.Repeat("That is none of them. "+question, 3)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := pick(t, prdMachine(t, tableConfig, tt.recording, "prd", "mine-teams"), tt.typed, tt.arg)
			if got.code != 0 || got.stderr != tt.stderr || !strings.HasPrefix(got.stdout, "#501  ") {
				t.Errorf("got %+v, want PR 501 and the question %q", got, tt.stderr)
			}
		})
	}
	// The recordings have no answer about PR 501.
	t.Run("not the first one", func(t *testing.T) {
		t.Parallel()
		got := pick(t, prdMachine(t, tableConfig, "prd-tickets", "prd-other"), "506\n", "PROJ-51")
		if got.code != 0 || got.stderr != twoOfTheTicket+question || !strings.HasPrefix(got.stdout, "#506  PROJ-51-UI. ") {
			t.Errorf("got %+v, want PR 506", got)
		}
	})
	t.Run("no answer", func(t *testing.T) {
		t.Parallel()
		got := pick(t, prdMachine(t, tableConfig, "prd-tickets"), "", "PROJ-51")
		if want := (result{1, "", twoOfTheTicket + question + "\nprt: no PR was picked\n"}); got != want {
			t.Errorf("got %+v, want %+v", got, want)
		}
	})
	// A script cannot answer, and a question that is not seen looks like a hang.
	for name, terminal := range map[string]cli.Terminal{"stdin is no terminal": {StdoutIsTTY: true, StderrIsTTY: true}, "stderr is no terminal": {StdinIsTTY: true, StdoutIsTTY: true}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := prdMachine(t, tableConfig, "prd-tickets")
			m.terminal = terminal
			got := m.run(t, "prd", "-p", "backend", "PROJ-51")
			if want := (result{1, "", twoOfTheTicket + "Give the number of one of them\n"}); got != want {
				t.Errorf("got %+v, want %+v", got, want)
			}
		})
	}
}

// prdAnswer is what GitHub answers about PR 7.
func prdAnswer(title, requests, reviews string) string {
	return `{"data": {"viewer": {"login": "your-login"}, "repository": {"nameWithOwner": "yourorg/backend", "pullRequest": {
		"number": 7, "title": "` + title + `", "url": "https://github.com/yourorg/backend/pull/7", "updatedAt": "2026-12-29T12:00:00Z",
		"headRefName": "limits", "headRefOid": "new", "baseRefName": "main", "author": {"__typename": "User", "login": "ann"},
		"reviewRequests": {"nodes": [` + requests + `]}, "reviews": {"pageInfo": {"hasNextPage": false}, "nodes": [` + reviews + `]}}}}}`
}

const (
	bobApproved = `{"id": "review-1", "state": "APPROVED", "submittedAt": "2026-12-02T09:00:00Z", "author": {"login": "bob"}, "commit": {"oid": "new"}}`
	asksWeb     = `{"requestedReviewer": {"combinedSlug": "yourorg/web"}}`
	noPRs       = `{"data": {"repository": {"nameWithOwner": "yourorg/backend", "pullRequests": {"nodes": []}}}}`
)

// A word in the form of a key can also be the name of a branch.
func TestPrdLooksForABranchNamedLikeATicket(t *testing.T) {
	t.Parallel()
	m := newMachine(t, tableConfig)
	m.http = &inTurn{searchAnswer(), `{"data": {"repository": {"nameWithOwner": "yourorg/backend", "pullRequests": {"nodes": [{"number": 7, "title": "x"}]}}}}`, prdAnswer("Title", "", "")}
	if got := m.run(t, "prd", "-p", "backend", "proj-51"); got.code != 0 || !strings.HasPrefix(got.stdout, "#7  Title\n") {
		t.Errorf("got %+v, want PR 7", got)
	}
}

// ownTeam is what GitHub answers when the user is on the team ops. moreTeams and moreMembers
// are true or false.
func ownTeam(moreTeams, moreMembers string) string {
	return `{"data": {"repositoryOwner": {"__typename": "Organization", "teams": {"pageInfo": {"hasNextPage": ` + moreTeams + `}, "nodes": [
		{"combinedSlug": "yourorg/ops", "ancestors": {"nodes": []}, "members": {"pageInfo": {"hasNextPage": ` + moreMembers + `, "endCursor": "abc"}, "nodes": [{"login": "your-login"}]}}]}}}}`
}

// Nothing that is not known may look like an approval of everyone.
func TestPrdSaysWhatIsNotKnown(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		answers inTurn
		stdout  string
		stderr  string
	}{
		"the members of a team that is asked": {
			inTurn{prdAnswer("Title", asksWeb, ""), `{"data": {"organization": {"team": null}}}`},
			"\nWaiting on:\n  yourorg/web  team  -\n",
			"prt: warning: the members of yourorg/web are not known, so the list has the team in place of those who still have to approve: GitHub did not return every member: no reason given\n",
		},
		"the teams of the user": {
			inTurn{prdAnswer("Title", "", bobApproved), ""},
			"\nApproved by:\n  bob    -\n\nAll reviewers have approved.\n",
			"prt: warning: your teams are not known, so no approval is marked with (team): GitHub answered with 502 Bad Gateway\n",
		},
		"a member of a large team of the user": {
			inTurn{prdAnswer("Title", "", bobApproved), ownTeam("false", "true"), ""},
			"\nApproved by:\n  bob    -\n\nAll reviewers have approved.\n",
			"prt: warning: an approval from one of your teams may lack its mark (team), because not every member of yourorg/ops is known (GitHub answered with 502 Bad Gateway)\n",
		},
		"all teams of the user": {
			inTurn{prdAnswer("Title", "", bobApproved), ownTeam("true", "false")},
			"\nApproved by:\n  bob    -\n\nAll reviewers have approved.\n",
			"prt: warning: an approval from one of your teams may lack its mark (team), because only the first 100 of your teams are looked at\n",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newMachine(t, tableConfig)
			m.http, m.now = &tt.answers, tableTime
			got := m.run(t, "prd", "-p", "backend", "7")
			if got.code != 0 || !strings.HasSuffix(got.stdout, tt.stdout) || got.stderr != tt.stderr {
				t.Errorf("got %+v, want stdout to end with %q and stderr %q", got, tt.stdout, tt.stderr)
			}
		})
	}
}

// The members of a team change rarely, as those of the user's own teams.
func TestPrdCachesTheMembersOfTeams(t *testing.T) {
	t.Parallel()
	const webTeam = `{"data": {"organization": {"team": {"members": {"pageInfo": {"hasNextPage": false}, "nodes": [{"login": "bob"}]}}}}}`
	for name, tt := range map[string]struct {
		config string
		second inTurn
	}{
		"by default":         {tableConfig, inTurn{prdAnswer("Title", asksWeb, "")}},
		"with team_cache: 0": {"preferences: {team_cache: 0}\n" + tableConfig, inTurn{prdAnswer("Title", asksWeb, ""), webTeam}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newMachine(t, tt.config)
			for _, answers := range []inTurn{{prdAnswer("Title", asksWeb, ""), webTeam}, tt.second} {
				m.http = &answers
				if got := m.run(t, "prd", "-p", "backend", "7"); got.code != 0 || got.stderr != "" || !strings.HasSuffix(got.stdout, "\n  bob  team:web  -\n") || len(answers) > 0 {
					t.Errorf("got %+v and %d answers left, want bob through the team web", got, len(answers))
				}
			}
		})
	}
}

// Each of these is a warning of its own, and the text is the same as without the failure.
func TestPrdWithoutACacheOrJira(t *testing.T) {
	t.Parallel()
	const webTeam = `{"data": {"organization": {"team": {"members": {"pageInfo": {"hasNextPage": false}, "nodes": []}}}}}`
	const requested, own = "the members of the teams that are asked for a review are not cached", "your teams are not cached"
	for name, tt := range map[string]struct {
		config  string
		answers inTurn
		want    []string
	}{
		"a team is asked":               {tableConfig, inTurn{prdAnswer("Title", asksWeb, ""), webTeam}, []string{requested}},
		"someone has approved":          {tableConfig, inTurn{prdAnswer("Title", "", bobApproved), noTeams}, []string{own}},
		"both":                          {tableConfig, inTurn{prdAnswer("Title", asksWeb, bobApproved), noTeams, webTeam}, []string{own}},
		"the cache is off":              {"preferences: {team_cache: 0}\n" + tableConfig, inTurn{prdAnswer("Title", asksWeb, bobApproved), noTeams, webTeam}, nil},
		"no team and no approval":       {tableConfig, inTurn{prdAnswer("Title", "", "")}, nil},
		"Jira does not give the status": {accountConfig, inTurn{prdAnswer("PROJ-7: Title", "", ""), "", ""}, []string{"the ticket statuses are missing"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newMachine(t, tt.config)
			m.http = roundTrip(func(req *http.Request) (*http.Response, error) {
				if req.URL.Host != "api.github.com" {
					return nil, errors.New("Jira is down")
				}
				return tt.answers.RoundTrip(req)
			})
			m.env["XDG_CACHE_HOME"], m.env["LocalAppData"] = "", ""
			got := m.run(t, "prd", "-p", "backend", "7")
			if got.code != 0 || !strings.HasPrefix(got.stdout, "#7  ") || strings.Count(got.stderr, "\n") != len(tt.want) {
				t.Fatalf("got %+v, want success and %d warnings", got, len(tt.want))
			}
			for _, want := range tt.want {
				if !strings.Contains(got.stderr, "prt: warning: "+want) {
					t.Errorf("stderr = %q, want a warning about %q", got.stderr, want)
				}
			}
		})
	}
}

// GitHub has the best match first, and not always the oldest PR.
func TestPrdListsTheOldestPRFirst(t *testing.T) {
	t.Parallel()
	m := newMachine(t, tableConfig)
	m.http = &inTurn{searchAnswer(titledPR("9", "PROJ-51 b"), titledPR("8", "PROJ-51 a"))}
	checkFailure(t, m.run(t, "prd", "-p", "backend", "PROJ-51"), "\n  #8  PROJ-51 a\n  #9  PROJ-51 b\n")
}

// The PR that is meant can be among those that were not looked at, also when another one has
// the ticket in its title. So none is opened, and no branch is tried either.
func TestPrdPicksNoPRFromACutSearch(t *testing.T) {
	t.Parallel()
	for name, titles := range map[string][]string{
		"no match":    {"PROJ-510"},
		"one match":   {"PROJ-51: first", "PROJ-52: relates to 51"},
		"two matches": {"PROJ-51: first", "PROJ-51: second"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var prs []string
			for i, title := range titles {
				prs = append(prs, titledPR(fmt.Sprint(7+i), title))
			}
			m := newMachine(t, tableConfig)
			m.http = &inTurn{strings.Replace(searchAnswer(prs...), `"hasNextPage": false`, `"hasNextPage": true`, 1), prdAnswer("Title", "", "")}
			got := pick(t, m, "7\n", "PROJ-51")
			const want = "prt: the search for PROJ-51 is incomplete, because GitHub finds more than 100 open PRs. Give the number of the PR\n"
			if got != (result{1, "", want}) {
				t.Errorf("got %+v, want exit code 1 and %q", got, want)
			}
		})
	}
}

// Two entries can differ only in upper and lower case. The one in the spelling of GitHub counts.
func TestPrdPrefersTheExactLoginForTelegram(t *testing.T) {
	t.Parallel()
	for login, handle := range map[string]string{"BOB": "upper", "bob": "exact"} {
		m := newMachine(t, "telegram_handles: {BOB: upper, bob: exact}\n"+tableConfig)
		m.http = &inTurn{prdAnswer("Title", `{"requestedReviewer": {"login": "`+login+`"}}`, "")}
		if got, want := runTableOf(t, m, "prd", false, "", "7"), "\n  "+login+"  requested  https://t.me/"+handle+"\n"; !strings.HasSuffix(got, want) {
			t.Errorf("got %q, want it to end with %q", got, want)
		}
	}
}

// The teams are in the cache since an earlier run, and their members cannot be added.
func TestPrdSaysWhenMembersCannotBeCached(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("the mode of a directory stops nobody here")
	}
	m := newMachine(t, tableConfig)
	m.http = &inTurn{prdAnswer("Title", "", bobApproved), ownTeam("false", "true"), ""}
	m.run(t, "prd", "-p", "backend", "7") // GitHub does not give the members
	directory := filepath.Join(m.env["XDG_CACHE_HOME"], "porthole")
	if err := os.Chmod(directory, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(directory, 0o700) })
	m.http = &inTurn{prdAnswer("Title", "", bobApproved), `{"data": {"organization": {"team": {"members": {"pageInfo": {"hasNextPage": false}, "nodes": [{"login": "bob"}]}}}}}`}
	got := m.run(t, "prd", "-p", "backend", "7")
	if want := "prt: warning: the members of your large teams are not cached, so every run asks GitHub for them: "; got.code != 0 ||
		!strings.HasPrefix(got.stderr, want) || strings.Count(got.stderr, "\n") != 1 || !strings.Contains(got.stdout, "\n  bob  (team)  -\n") {
		t.Errorf("got %+v, want bob with the mark and only the warning %q", got, want)
	}
}

// Other people write the title, and it must not control the terminal.
func TestPrdCleansTheTitle(t *testing.T) {
	t.Parallel()
	m := newMachine(t, tableConfig)
	m.http = &inTurn{prdAnswer("\\u001b[2JTwo\\nlines", "", "")}
	if got := runTableOf(t, m, "prd", true, "", "7"); !strings.HasPrefix(got, "\x1b[32m#7\x1b[0m  Two lines\n") {
		t.Errorf("got %q, want a title without codes on one line", got)
	}
}

func TestPrdErrors(t *testing.T) {
	t.Parallel()
	const forms = "Give the number of a PR, the key of a ticket, a link to one of them, or the name of a branch"
	for name, tt := range map[string]struct {
		answers inTurn
		args    []string
		want    string
	}{
		"no argument":            {nil, nil, "no PR is given. " + forms},
		"two arguments":          {nil, []string{"7", "8"}, "2 arguments are given, and prd shows one PR. " + forms},
		"an interval of numbers": {nil, []string{"--watch", "10", "886"}, "An interval after --watch needs a unit, such as 10m"},
		"an interval at the end": {nil, []string{"PROJ-51", "--watch", "10"}, "An interval after --watch needs a unit, such as 10m"},
		"two branches to watch":  {nil, []string{"one", "two", "--watch"}, "2 arguments are given, and prd shows one PR. " + forms},
		"a PR of another repo":   {nil, []string{"https://github.com/yourorg/web/pull/7"}, "the link is to a PR of yourorg/web"},
		"no such PR": {
			inTurn{`{"data": {"viewer": {"login": "your-login"}, "repository": {"nameWithOwner": "yourorg/backend", "pullRequest": null}}}`},
			[]string{"7"},
			"yourorg/backend has no PR #7",
		},
		"no PR of the ticket":        {inTurn{searchAnswer(titledPR("8", "PROJ-510")), noPRs}, []string{"PROJ-51"}, "no open PR has the ticket PROJ-51 in its title, or is from a branch with that name\n"},
		"no PR of the linked ticket": {inTurn{searchAnswer()}, []string{"https://yourorg.atlassian.net/browse/PROJ-51"}, "no open PR has the ticket PROJ-51 in its title\n"},
		"no PR of the branch":        {inTurn{noPRs}, []string{"limits"}, `no open PR is from a branch named "limits"` + "\n"},
		"the search fails":           {inTurn{""}, []string{"PROJ-51"}, "find the PR of PROJ-51: GitHub answered with 502 Bad Gateway"},
		"the branch lookup fails":    {inTurn{""}, []string{"limits"}, `find the PR of the branch "limits": GitHub answered with 502 Bad Gateway`},
		"a token of someone else":    {inTurn{strings.Replace(prdAnswer("Title", "", ""), "your-login", "ann", 1)}, []string{"7"}, "belongs to ann, but the username of the profile is your-login"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newMachine(t, strings.Replace(tableConfig, "{repo:", "{username: your-login, repo:", 1))
			m.http = &tt.answers
			checkFailure(t, m.run(t, append([]string{"prd", "-p", "backend"}, tt.args...)...), tt.want)
		})
	}
}

func TestPrdStoppedDuringALookupPrintsNothing(t *testing.T) {
	t.Parallel()
	for during, answers := range map[string]inTurn{
		"look up your teams: context canceled":                                           {prdAnswer("Title", "", bobApproved)},
		"look up the members of the teams that are asked for a review: context canceled": {prdAnswer("Title", asksWeb, "")},
	} {
		t.Run(during, func(t *testing.T) {
			t.Parallel()
			m := newMachine(t, tableConfig)
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			m.ctx = ctx
			m.http = roundTrip(func(req *http.Request) (*http.Response, error) {
				if len(answers) == 0 {
					stop()
					return nil, ctx.Err()
				}
				return answers.RoundTrip(req)
			})
			if got, want := m.run(t, "prd", "-p", "backend", "7"), (result{1, "", "prt: " + during + "\n"}); got != want {
				t.Errorf("got %+v, want %+v", got, want)
			}
		})
	}
}

// The search for the PR and the question which one is meant are before the first refresh, and
// not repeated. A number on its own after --watch is the PR.
func TestPrdWatchRefreshes(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		args     []string
		answers  inTurn
		interval time.Duration
		header   string
	}{
		"a number after --watch": {[]string{"--watch", "7"}, nil, 5 * time.Minute, "Every 5m: prt prd --profile backend 7 (Ctrl-C to stop)\n"},
		"an interval":            {[]string{"-w", "10m", "7"}, nil, 10 * time.Minute, "Every 10m: prt prd --profile backend 7 (Ctrl-C to stop)\n"},
		"a ticket":               {[]string{"PROJ-51", "-w"}, inTurn{searchAnswer(titledPR("7", "PROJ-51: Limits"))}, 5 * time.Minute, "Every 5m: prt prd --profile backend PROJ-51 (Ctrl-C to stop)\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				m := newMachine(t, tableConfig)
				m.terminal = cli.Terminal{StdoutIsTTY: true, StderrIsTTY: true}
				answers := append(tt.answers, prdAnswer("First", "", ""), prdAnswer("Second", "", ""), "")
				m.http = &answers
				w := startWatching(t, m, append([]string{"prd", "-p", "backend"}, tt.args...)...)
				for _, title := range []string{"First", "Second"} {
					got := screen(t, w.output.String())
					if !strings.HasPrefix(got, tt.header) || !strings.Contains(got, title) || strings.Count(got, "#7") != 1 {
						t.Errorf("the screen shows %q, want %q and one PR named %s", got, tt.header, title)
					}
					w.after(tt.interval)
				}
				if got := screen(t, w.after(time.Second)); !strings.Contains(got, "Second") || !strings.Contains(got, "502 Bad Gateway") {
					t.Errorf("the screen shows %q, want the last text and the failure", got)
				}
				if code := w.stop(t); code != 0 {
					t.Errorf("exit code = %d, want 0", code)
				}
			})
		})
	}
}

func TestPrdHasNoJSON(t *testing.T) {
	t.Parallel()
	checkFailure(t, newMachine(t, tableConfig).run(t, "prd", "--json", "7"), "unknown flag: --json")
}
