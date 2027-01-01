package cli_test

import (
	"flag"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/ek-hystax/porthole/internal/cli"
	"github.com/ek-hystax/porthole/internal/parity"
	"github.com/ek-hystax/porthole/internal/replay"
)

var update = flag.Bool("update", false, "store what the commands print as the expected tables")

const tableConfig = `
github: {token: fake-config-token}
profiles: {backend: {repo: yourorg/backend, approval_threshold: 2, jira_prefix: PROJ, thread_watch_users: [some-bot, "A-Lead[bot]"]}}
`

const (
	// siteConfig is tableConfig with a Jira site, and accountConfig also has an account
	// for it.
	siteConfig    = "jira: {site: https://yourorg.atlassian.net}\n" + tableConfig
	accountConfig = "jira: {site: https://yourorg.atlassian.net, email: you@example.com, token: fake-jira-token}\n" + tableConfig
)

// tableTime is the time of the recordings of todo-table.
var tableTime = time.Date(2026, 12, 29, 14, 0, 0, 0, time.UTC)

// tableMachine is a machine with the recordings of todo-table, which are written by
// hand. Together the PRs have every value that a cell can have after a lookup that
// did not fail. Of the failures they have those that gh-pr-tools goes on after: PR 206
// is missing among the threads, and later pages of the threads and the files of PR 204
// fail. One team has more members than the first answer.
func tableMachine(t *testing.T, config string, long bool) *machine {
	t.Helper()
	m := newMachine(t, config)
	dirs := []string{filepath.Join("testdata", "recordings", "todo-table")}
	if long {
		dirs = append(dirs, filepath.Join("testdata", "recordings", "todo-table-long"))
	}
	if config == accountConfig {
		dirs = append(dirs, filepath.Join("testdata", "recordings", "todo-table-jira"))
	}
	m.http, m.now = replay.New(t, dirs...), tableTime
	return m
}

const tableWarnings = `prt: warning: GitHub did not return the review threads of #206: Could not resolve to a PullRequest with the number of 206.
prt: warning: some review threads may be missing or wrong, because GitHub did not return everything about #204: Something went wrong
prt: warning: GitHub did not return the viewed files of #206: Could not resolve to a PullRequest with the number of 206.
prt: warning: some viewed files may be missing or wrong, because GitHub did not return everything about #204: Something went wrong
`

// runTable runs todo with a terminal, or with a pipe, and returns the table.
func runTable(t *testing.T, m *machine, terminal bool, warnings string, args ...string) string {
	t.Helper()
	return runTableOf(t, m, "todo", terminal, warnings, args...)
}

func runTableOf(t *testing.T, m *machine, command string, terminal bool, warnings string, args ...string) string {
	t.Helper()
	m.terminal = cli.Terminal{StdoutIsTTY: terminal}
	got := m.run(t, append([]string{command, "-p", "backend"}, args...)...)
	if got.code != 0 || got.stderr != warnings {
		t.Fatalf("exit code = %d, stderr = %q, want 0 and %q", got.code, got.stderr, warnings)
	}
	return got.stdout
}

// glyph is a character of the output with the look that the codes give it.
type glyph struct {
	char        rune
	style, link string
}

var (
	styleCode = regexp.MustCompile(`^\x1b\[([0-9;]*)m`)
	linkCode  = regexp.MustCompile(`^\x1b\]8;;([^\x1b]*)\x1b\\`)
)

// glyphs reads an output as a terminal does, line by line.
func glyphs(t *testing.T, text string) [][]glyph {
	t.Helper()
	lines := [][]glyph{nil}
	var now glyph
	for text != "" {
		if code := styleCode.FindStringSubmatch(text); code != nil {
			now.style = strings.TrimPrefix(code[1], "0")
			text = text[len(code[0]):]
			continue
		}
		if code := linkCode.FindStringSubmatch(text); code != nil {
			now.link = code[1]
			text = text[len(code[0]):]
			continue
		}
		char := []rune(text)[0]
		text = text[len(string(char)):]
		switch char {
		case '\x1b':
			t.Fatalf("an unknown code before %.20q", text)
		case '\n':
			lines = append(lines, nil)
		default:
			now.char = char
			lines[len(lines)-1] = append(lines[len(lines)-1], now)
		}
	}
	return lines
}

// describe writes each part of a line that looks the same with its look.
func describe(line []glyph) []string {
	var parts []string
	var last glyph
	for _, g := range line {
		if len(parts) == 0 || g.style != last.style || g.link != last.link {
			parts = append(parts, fmt.Sprintf("[%s %s] ", g.style, g.link))
		}
		parts[len(parts)-1] += string(g.char)
		last = g
	}
	return parts
}

// The stored tables are what gh-pr-tools prints for the same answers of GitHub. Every
// character has to be the same, with its colour and its link. testdata/legacy/SOURCE says
// where the tables come from.
func TestTheTodoTableMatchesGhPrTools(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		file   string
		config string
		long   bool
		args   []string
	}{
		"default":            {"todo.txt", siteConfig, false, nil},
		"--long":             {"todo-long.txt", siteConfig, true, []string{"--long"}},
		"everything shorter": {"todo-short.txt", siteConfig, true, []string{"-l", "-s", "-S"}},
		"ticket statuses":    {"todo-statuses.txt", accountConfig, true, []string{"--long"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			table := runTable(t, tableMachine(t, tt.config, tt.long), true, tableWarnings, append(tt.args, "--include-drafts")...)
			checkLegacyTable(t, tt.file, table)
		})
	}
}

// checkLegacyTable compares a table with a stored one of gh-pr-tools. Each of changes makes
// one intended difference to the old table first. Everything else has to be the same.
func checkLegacyTable(t *testing.T, file, table string, changes ...func(old string) string) {
	t.Helper()
	stored, err := os.ReadFile(filepath.Join("testdata", "legacy", file))
	if err != nil {
		t.Fatal(err)
	}
	old := strings.NewReplacer("␛", "\x1b", "|\n", "\n").Replace(string(stored))
	for _, change := range changes {
		old = change(old)
	}
	// The check on a live repo compares in this way.
	if result := parity.CompareText(old, table); result.String() != "same" {
		t.Errorf("the parity check says: %s", result)
	}
	want, got := glyphs(t, old), glyphs(t, table)
	if len(got) != len(want) {
		t.Fatalf("got %d lines, want %d", len(got), len(want))
	}
	for i, line := range want {
		if diff := cmp.Diff(describe(line), describe(got[i])); diff != "" {
			t.Errorf("line %d (-gh-pr-tools +porthole):\n%s", i+1, diff)
		}
	}
}

// readable writes the codes as tags, such as <green>...</> and <link ...>...</link>.
func readable(text string) string {
	names := []string{
		"\x1b[0m", "</>", "\x1b]8;;\x1b\\", "</link>",
		"\x1b[2m", "<dim>", "\x1b[31m", "<red>", "\x1b[32m", "<green>", "\x1b[33m", "<yellow>", "\x1b[36m", "<cyan>",
		"\x1b[1;31m", "<bold red>", "\x1b[4;36m", "<linked>",
	}
	text = strings.NewReplacer(names...).Replace(text)
	return regexp.MustCompile(`\x1b\]8;;([^\x1b]*)\x1b\\`).ReplaceAllString(text, "<link $1>")
}

// checkGolden compares with a stored table. "go test ./internal/cli -update" stores the
// new one. Each line ends in a bar there, so that no editor cuts the spaces off.
func checkGolden(t *testing.T, name, got string) {
	t.Helper()
	got = strings.ReplaceAll(readable(got), "\n", "|\n")
	path := filepath.Join("testdata", "golden", name)
	if *update {
		writeFile(t, path, got)
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v. Run the test with -update to make the file", err)
	}
	if diff := cmp.Diff(strings.Split(string(want), "\n"), strings.Split(got, "\n")); diff != "" {
		t.Errorf("%s (-want +got):\n%s", name, diff)
	}
}

func TestTheTodoTable(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		machine  func(t *testing.T) *machine
		warnings string
		args     []string
	}{
		"todo-table":          {func(t *testing.T) *machine { return tableMachine(t, tableConfig, false) }, tableWarnings, []string{"-d"}},
		"todo-table-long":     {func(t *testing.T) *machine { return tableMachine(t, tableConfig, true) }, tableWarnings, []string{"-d", "--long"}},
		"todo-table-statuses": {func(t *testing.T) *machine { return tableMachine(t, accountConfig, false) }, tableWarnings, []string{"-d"}},
		"todo-table-short":    {func(t *testing.T) *machine { return tableMachine(t, tableConfig, false) }, tableWarnings, []string{"-d", "--short-links", "--short-labels"}},
		// The width of a title is that on the screen, and a title has no codes.
		"todo-table-titles": {titlesMachine, "", nil},
		"todo-table-empty":  {func(t *testing.T) *machine { return todoMachine(t, todoConfig, "todo-empty") }, "", nil},
		// Every failure has its warning, also where the cell is the same as without one.
		"todo-table-failures": {failuresMachine, failuresWarnings, []string{"--long"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			plain := runTable(t, tt.machine(t), false, tt.warnings, tt.args...)
			if strings.Contains(plain, "\x1b") {
				t.Errorf("the piped table has escape codes:\n%q", plain)
			}
			checkGolden(t, name+".txt", plain)
			coloured := runTable(t, tt.machine(t), true, tt.warnings, tt.args...)
			checkGolden(t, name+".colour.txt", coloured)
			var characters strings.Builder
			for i, line := range glyphs(t, coloured) {
				if i > 0 {
					characters.WriteByte('\n')
				}
				for _, g := range line {
					characters.WriteRune(g.char)
				}
			}
			check(t, "the table without its codes", strings.Split(plain, "\n"), strings.Split(characters.String(), "\n"))
		})
	}
}

// titlesMachine has PRs with titles and a login that someone made up to do harm, or
// that are not in English.
func titlesMachine(t *testing.T) *machine {
	t.Helper()
	m := newMachine(t, todoConfig)
	m.now = tableTime
	var prs, details []string
	for i, title := range []string{
		"A plain title",
		"\\u001b[31mRed\\u001b[0m and \\u001b]8;;https://example.com\\u001b\\\\linked\\u001b]8;;\\u001b\\\\",
		"Two\\nlines, a\\ttab and a \\u202etrick",
		"修正 the 🚢 and the 👩\u200d💻",
		strings.Repeat("🚢", 85),
		strings.Repeat("x", 78) + "\\u001b[31mRed", // the code is where the title is cut
	} {
		number := fmt.Sprint(301 + i)
		prs = append(prs, strings.Replace(titledPR(number, title), `"login": "ann"`, `"login": "an\u001b[7mn"`, 1))
		details = append(details, `"pr`+number+`": `+noDetails)
	}
	m.http = &inTurn{searchAnswer(prs...), noTeams, `{"data": {"repository": {` + strings.Join(details, ", ") + `}}}`}
	return m
}

// titledPR is a PR in the answer to a search that asks for the user.
func titledPR(number, title string) string {
	return strings.Replace(searchedPR(number, "your-login", "false"), "{", `{"title": "`+title+`", "author": {"__typename": "User", "login": "ann"},
		"url": "https://github.com/yourorg/backend/pull/`+number+`", `, 1)
}

// noDetails is the answer for a PR without threads and files.
const noDetails = `{"reviewThreads": {"pageInfo": {"hasNextPage": false}, "nodes": []}, "changedFiles": 0, "files": {"pageInfo": {"hasNextPage": false}, "nodes": []}}`

const failuresWarnings = `prt: warning: your teams are not known, so a PR that asks only a team of yours may be missing, or be listed as not requested from you: GitHub answered with 502 Bad Gateway
prt: warning: GitHub did not return the review threads of #401: Too slow
prt: warning: some review threads may be missing or wrong, because GitHub did not return everything about #404: Too slow
prt: warning: GitHub did not return the viewed files of #401, #402: Too slow
prt: warning: some viewed files may be missing or wrong, because GitHub did not return everything about #404: GitHub answered with 502 Bad Gateway
prt: warning: GitHub did not return the CI checks of #401, #402: Too slow; a new commit was pushed during the lookup
prt: warning: GitHub did not return the sizes and merge states of #401: No access
prt: warning: only the first 100 checks of a PR are looked at, and these have more: #403. Their CI state may be wrong
prt: warning: how many approvals are from your teams is not known, and the table has a ? for it
`

// failuresMachine has a GitHub that fails in a part of every lookup.
func failuresMachine(t *testing.T) *machine {
	t.Helper()
	m := newMachine(t, todoConfig)
	m.now = tableTime
	const (
		// The PRs of searchedPR have no head.
		noChecks = `{"headRefOid": "", "rollupCommits": {"nodes": [{"commit": {"statusCheckRollup": null}}]}}`
		cutList  = `{"headRefOid": "", "rollupCommits": {"nodes": [{"commit": {"statusCheckRollup": {"contexts": {"pageInfo": {"hasNextPage": true}, "nodes": [
			{"__typename": "StatusContext", "context": "deploy", "state": "SUCCESS", "createdAt": "2026-12-01T09:00:00Z"}]}}}}]}}`
		// Every file that is known is viewed, which does not make it all of them. The last
		// comment of the thread is missing, and it could be an answer.
		cutFiles = `{"reviewThreads": {"pageInfo": {"hasNextPage": false}, "nodes": [{"isResolved": false, "comments": {"totalCount": 2, "nodes": [{"author": {"login": "your-login"}}]}, "lastComments": null}]},
			"changedFiles": 1, "files": {"pageInfo": {"hasNextPage": true, "endCursor": "abc"}, "nodes": [{"viewerViewedState": "VIEWED"}]}}`
		size = `{"headRefOid": "", "changedFiles": 1, "additions": 2, "deletions": 3, "mergeable": "MERGEABLE", "mergeStateStatus": "CLEAN"}`
	)
	tooSlow := func(paths ...string) string {
		var errs []string
		for _, path := range paths {
			errs = append(errs, `{"path": ["repository", `+path+`], "message": "Too slow"}`)
		}
		return `"errors": [` + strings.Join(errs, ", ") + `]`
	}
	// Only here it matters that the teams are not known.
	approved := strings.Replace(titledPR("403", "Title of 403"), `"nodes": []}}`,
		`"nodes": [{"id": "review-1", "state": "APPROVED", "submittedAt": "2026-12-02T09:00:00Z", "author": {"login": "bob"}, "commit": {"oid": ""}}]}}`, 1)
	m.http = &inTurn{
		searchAnswer(titledPR("401", "Title of 401"), titledPR("402", "Title of 402"), approved, titledPR("404", "Title of 404")),
		"", // the teams
		`{"data": {"repository": {"pr401": null, "pr402": ` + strings.Replace(noDetails, `"files": {"pageInfo": {"hasNextPage": false}, "nodes": []}`, `"files": null`, 1) +
			`, "pr403": ` + noDetails + `, "pr404": ` + cutFiles + `}}, ` + tooSlow(`"pr401"`, `"pr402", "files"`, `"pr404", "reviewThreads", "nodes", 0, "lastComments"`) + `}`,
		"", // the second page of the files of PR 404
		`{"data": {"repository": {"pr401": null, "pr402": {"headRefOid": "new", "rollupCommits": {"nodes": []}}, "pr403": ` + cutList + `, "pr404": ` + noChecks + `}}, ` + tooSlow(`"pr401"`) + `}`,
		`{"data": {"repository": {"pr401": null, "pr402": ` + size + `, "pr403": ` + size + `, "pr404": ` + size + `}}, "errors": [{"path": ["repository", "pr401"], "message": "No access"}]}`,
	}
	return m
}

// A lookup that fails as a whole takes nothing else away.
func TestTheTodoTableWithoutAnyDetails(t *testing.T) {
	t.Parallel()
	m := newMachine(t, todoConfig)
	m.now = tableTime
	m.http = &inTurn{searchAnswer(titledPR("401", "Title of 401")), noTeams, "", "", ""}
	got := runTable(t, m, false, `prt: warning: the review threads and viewed files are missing: GitHub answered with 502 Bad Gateway
prt: warning: the CI checks are missing: GitHub answered with 502 Bad Gateway
prt: warning: the sizes and merge states are missing: GitHub answered with 502 Bad Gateway
`, "--long", "-s")
	want := []string{
		"TITLE", "PR", "AUTHOR", "STATUS", "MINE", "APPROVALS", "THREADS", "VIEWED", "NEW CHANGES", "PENDING SINCE", "UPDATED", "CI", "AGE", "SIZE", "MERGE",
	}
	row := []string{"Title of 401", "#401", "ann", "Awaiting Approval", "-", "0/1 (team 0)", "-", "-", "-", "4w ago", "4w ago", "?", "4w ago", "?", "?"}
	check(t, "table", [][]string{want, row}, cellsOf(got))
}

func TestThePreferencesForTheTable(t *testing.T) {
	t.Parallel()
	const (
		link, number = "https://github.com/yourorg/backend/pull/202", "#202"
		long, short  = "6 (2 pending, 1 answered, 3 resolved)", "6 (2P 1A 3R)"
	)
	for name, tt := range map[string]struct {
		preferences string
		args        []string
		pr, threads string
	}{
		"neither":                 {"", nil, link, long},
		"--short-links":           {"", []string{"--short-links"}, number, long},
		"--short-labels":          {"", []string{"--short-labels"}, link, short},
		"short_links":             {"short_links: true", nil, number, long},
		"short_labels":            {"short_labels: true", nil, link, short},
		"both flags beat a true":  {"short_links: true, short_labels: true", []string{"--short-links=false", "--short-labels=false"}, link, long},
		"both flags beat a false": {"short_links: false, short_labels: false", []string{"-s", "-S"}, number, short},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := tableMachine(t, "preferences: {include_drafts: true, "+tt.preferences+"}\n"+tableConfig, false)
			row := cellsOf(runTable(t, m, false, tableWarnings, tt.args...))[2]
			check(t, "PR and THREADS", []string{tt.pr, tt.threads}, []string{row[1], row[6]})
		})
	}
}

// The colour says how long a PR has waited, as in gh-pr-tools.
func TestTheColourOfPendingSince(t *testing.T) {
	t.Parallel()
	const day = 24 * time.Hour
	for _, tt := range []struct {
		waited time.Duration
		want   string
	}{
		{day - time.Second, "<dim>23h ago</>"},
		{day, "1d ago"},
		{3*day - time.Second, "2d ago"},
		{3 * day, "<yellow>3d ago</>"},
		{7*day - time.Second, "<yellow>6d ago</>"},
		{7 * day, "<bold red>1w ago</>"},
	} {
		t.Run(tt.waited.String(), func(t *testing.T) {
			t.Parallel()
			m := newMachine(t, todoConfig)
			// The time when the PR of the answer was opened.
			m.now = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC).Add(tt.waited)
			m.http = &inTurn{searchAnswer(titledPR("401", "Title of 401")), noTeams, `{"data": {"repository": {"pr401": ` + noDetails + `}}}`}
			row := strings.Split(readable(runTable(t, m, true, "")), "\n")[1]
			cells := strings.Split(strings.TrimRight(row, " "), "  ")
			check(t, "the last cell", tt.want, strings.TrimLeft(cells[len(cells)-1], " "))
		})
	}
}

// Without PRs there is no cell that needs an explanation.
func TestAnEmptyTableHasNoWarningAboutApprovals(t *testing.T) {
	t.Parallel()
	m := newMachine(t, todoConfig)
	m.http = &inTurn{searchAnswer(), ""}
	got := runTable(t, m, false, `prt: warning: your teams are not known, so a PR that asks only a team of yours may be missing, or be listed as not requested from you: GitHub answered with 502 Bad Gateway
`)
	if strings.Count(got, "\n") != 1 {
		t.Errorf("got %q, want only the titles", got)
	}
}

func TestWhenTheTableHasColoursAndLinks(t *testing.T) {
	t.Parallel()
	const colour, link = "\x1b[2m", "\x1b]8;;https://github.com/yourorg/backend/pull/401\x1b\\"
	tty := cli.Terminal{StdoutIsTTY: true}
	for name, tt := range map[string]struct {
		terminal       cli.Terminal
		env            map[string]string
		colours, links bool
	}{
		"a terminal":              {tty, nil, true, true},
		"a pipe":                  {cli.Terminal{StdinIsTTY: true}, nil, false, false},
		"NO_COLOR":                {tty, map[string]string{"NO_COLOR": "1"}, false, true},
		"NO_COLOR is empty":       {tty, map[string]string{"NO_COLOR": ""}, true, true},
		"another TERM":            {tty, map[string]string{"TERM": "xterm-256color"}, true, true},
		"TERM is dumb":            {tty, map[string]string{"TERM": "dumb"}, false, false},
		"a console without codes": {cli.Terminal{StdoutIsTTY: true, StdoutIsPlain: true}, nil, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newMachine(t, todoConfig)
			m.http = &inTurn{searchAnswer(titledPR("401", "Title of 401")), noTeams, `{"data": {"repository": {"pr401": ` + noDetails + `}}}`}
			m.terminal = tt.terminal
			maps.Copy(m.env, tt.env)
			got := m.run(t, "todo", "-p", "backend")
			if got.code != 0 || got.stderr != "" || !strings.Contains(got.stdout, "Title of 401") {
				t.Fatalf("got %+v, want the PR", got)
			}
			if colours, links := strings.Contains(got.stdout, colour), strings.Contains(got.stdout, link); colours != tt.colours || links != tt.links {
				t.Errorf("colours: %v, links: %v, want %v and %v:\n%q", colours, links, tt.colours, tt.links, got.stdout)
			}
			if !tt.colours && !tt.links && strings.Contains(got.stdout, "\x1b") {
				t.Errorf("the output has a code:\n%q", got.stdout)
			}
		})
	}
}

// cellsOf splits a plain table at the places where its titles start.
func cellsOf(text string) [][]string {
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	starts := regexp.MustCompile(`[^ ]+(?: [^ ]+)*`).FindAllStringIndex(lines[0], -1)
	table := make([][]string, len(lines))
	for i, line := range lines {
		for j, start := range starts {
			end := len(line)
			if j+1 < len(starts) {
				end = starts[j+1][0]
			}
			table[i] = append(table[i], strings.TrimSpace(line[start[0]:end]))
		}
	}
	return table
}
