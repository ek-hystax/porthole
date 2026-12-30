package cli_test

import (
	"context"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

const (
	siteHost    = "https://yourorg.atlassian.net"
	gateway     = "https://api.atlassian.com/ex/jira/"
	bulkFetch   = "/rest/api/3/issue/bulkfetch"
	withCloudID = `{"cloudId": "cloud-1"}`
	// approvedTicket is the answer of Jira for the ticket of branchPR.
	approvedTicket = `{"issueErrors": [], "issues": [{"key": "PROJ-7", "fields": {"status": {"name": "Approved"}}}]}`

	ticketConfig = `
github: {token: fake-config-token}
jira: {site: https://yourorg.atlassian.net, email: you@example.com, token: fake-jira-token}
profiles: {backend: {repo: yourorg/backend, jira_prefix: PROJ}}
`
)

// jiraRequest is a request that Jira got.
type jiraRequest struct{ URL, Email, Token, ContentType, Body string }

// fakeJira is a Jira beside a GitHub that has one PR. The branch of the PR is in branch.
type fakeJira struct {
	branch string
	// answers has the answer for each address. An address that is not here cannot be
	// reached.
	answers map[string]response

	mu       sync.Mutex
	github   *inTurn
	requests []jiraRequest
}

func (f *fakeJira) RoundTrip(req *http.Request) (*http.Response, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if req.URL.Host == "api.github.com" {
		return f.github.RoundTrip(req)
	}
	got := jiraRequest{URL: req.URL.String(), ContentType: req.Header.Get("Content-Type")}
	got.Email, got.Token, _ = req.BasicAuth()
	if req.Body != nil {
		defer req.Body.Close()
		body, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		got.Body = string(body)
	}
	f.requests = append(f.requests, got)
	answer, ok := f.answers[got.URL]
	if !ok {
		return nil, io.ErrUnexpectedEOF
	}
	header := http.Header{}
	if answer.status >= 300 && answer.status < 400 {
		header.Set("Location", "https://login.example.com/")
	}
	return &http.Response{StatusCode: answer.status, Header: header, Body: io.NopCloser(strings.NewReader(answer.body)), Request: req}, nil
}

// ticketMachine is a machine whose GitHub has one PR with this branch.
func ticketMachine(t *testing.T, config string, jira *fakeJira) *machine {
	t.Helper()
	pr := strings.Replace(titledPR("401", "Title of 401"), "{", `{"headRefName": "`+jira.branch+`", `, 1)
	jira.github = &inTurn{searchAnswer(pr), noTeams, `{"data": {"repository": {"pr401": ` + noDetails + `}}}`}
	m := newMachine(t, config)
	m.http, m.now = jira, tableTime
	return m
}

// ticketCells returns the two Jira cells of the PR.
func ticketCells(t *testing.T, m *machine, warnings string, args ...string) []string {
	t.Helper()
	table := cellsOf(runTable(t, m, false, warnings, args...))
	header := table[0]
	check(t, "the last titles", []string{"JIRA", "JIRA STATUS"}, header[len(header)-2:])
	return table[1][len(header)-2:]
}

func ok(body string) response { return response{status: http.StatusOK, body: body} }

// Some sites take the token only at the address with the cloud ID, and others have none.
func TestTheStatusComesFromTheAddressOfTheSite(t *testing.T) {
	t.Parallel()
	const tenantInfo = siteHost + "/_edge/tenant_info"
	for name, tt := range map[string]struct {
		site   string
		tenant response
		want   string
	}{
		"a cloud ID":                           {siteHost, ok(withCloudID), gateway + "cloud-1"},
		"no cloud ID":                          {siteHost, ok(`{}`), siteHost},
		"no such page":                         {siteHost, response{status: http.StatusNotFound, body: "<html>"}, siteHost},
		"a page in place of the cloud ID":      {siteHost, ok("<html>"), siteHost},
		"a cloud ID that leads somewhere else": {siteHost, ok(`{"cloudId": "../../other"}`), siteHost},
		"a slash at the end of the site":       {siteHost + "/", ok(withCloudID), gateway + "cloud-1"},
		"the address of the tickets":           {siteHost + "/browse/", ok(`{}`), siteHost},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			jira := &fakeJira{branch: "PROJ-7", answers: map[string]response{tenantInfo: tt.tenant, tt.want + bulkFetch: ok(approvedTicket)}}
			m := ticketMachine(t, strings.Replace(ticketConfig, siteHost, tt.site, 1), jira)
			check(t, "cells", []string{siteHost + "/browse/PROJ-7", "Approved"}, ticketCells(t, m, ""))
			// The first request goes out without the token.
			check(t, "requests", []jiraRequest{
				{URL: tenantInfo},
				{tt.want + bulkFetch, "you@example.com", "fake-jira-token", "application/json", `{"issueIdsOrKeys":["PROJ-7"],"fields":["status"]}`},
			}, jira.requests)
		})
	}
}

// Each profile can have a Jira of its own, and the token can come from the environment.
func TestTheAccountForJira(t *testing.T) {
	t.Parallel()
	const own = `
github: {token: fake-config-token}
jira: {site: https://yourorg.atlassian.net, email: you@example.com, token: fake-jira-token}
profiles: {backend: {repo: yourorg/backend, jira_prefix: PROJ, jira: {site: https://jira.example.com, email: work@example.com, token: fake-work-token}}}
`
	for name, tt := range map[string]struct {
		config, env        string
		site, email, token string
	}{
		"the top-level block":    {ticketConfig, "", siteHost, "you@example.com", "fake-jira-token"},
		"the block of a profile": {own, "", "https://jira.example.com", "work@example.com", "fake-work-token"},
		"the environment":        {ticketConfig, "fake-env-token", siteHost, "you@example.com", "fake-env-token"},
		"both":                   {own, "fake-env-token", "https://jira.example.com", "work@example.com", "fake-env-token"},
		"a token only outside":   {strings.Replace(ticketConfig, ", token: fake-jira-token", "", 1), "fake-env-token", siteHost, "you@example.com", "fake-env-token"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			jira := &fakeJira{branch: "PROJ-7", answers: map[string]response{
				tt.site + "/_edge/tenant_info": ok(`{}`), tt.site + bulkFetch: ok(approvedTicket),
			}}
			m := ticketMachine(t, tt.config, jira)
			m.env["JIRA_API_TOKEN"] = tt.env
			check(t, "cells", []string{tt.site + "/browse/PROJ-7", "Approved"}, ticketCells(t, m, ""))
			last := jira.requests[len(jira.requests)-1]
			check(t, "account", []string{tt.email, tt.token}, []string{last.Email, last.Token})
		})
	}
}

// Without an account the link is still of use, and it is no mistake that needs a warning.
func TestTicketsWithoutAnAccountHaveALinkOnly(t *testing.T) {
	t.Parallel()
	for name, config := range map[string]string{
		"no token":  strings.Replace(ticketConfig, ", token: fake-jira-token", "", 1),
		"no email":  strings.Replace(ticketConfig, ", email: you@example.com", "", 1),
		"only site": strings.Replace(ticketConfig, ", email: you@example.com, token: fake-jira-token", "", 1),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			jira := &fakeJira{branch: "PROJ-7"}
			check(t, "cells", []string{siteHost + "/browse/PROJ-7", "-"}, ticketCells(t, ticketMachine(t, config, jira), ""))
			check(t, "requests", nil, jira.requests)
		})
	}
}

func TestWithoutASiteThereAreNoJiraColumns(t *testing.T) {
	t.Parallel()
	for name, jiraBlock := range map[string]string{
		"no block":               "",
		"a block without a site": "jira: {email: you@example.com, token: fake-jira-token}",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			jira := &fakeJira{branch: "PROJ-7"}
			config := strings.Replace(ticketConfig, "jira: {site: https://yourorg.atlassian.net, email: you@example.com, token: fake-jira-token}", jiraBlock, 1)
			got := runTable(t, ticketMachine(t, config, jira), false, "")
			if strings.Contains(got, "JIRA") || strings.Contains(got, "PROJ-7") {
				t.Errorf("the table has a ticket:\n%s", got)
			}
			check(t, "requests", nil, jira.requests)
		})
	}
}

// A profile can turn off the shared block with an empty one of its own.
func TestAnEmptyBlockOfAProfileTurnsJiraOff(t *testing.T) {
	t.Parallel()
	jira := &fakeJira{branch: "PROJ-7"}
	got := runTable(t, ticketMachine(t, strings.Replace(ticketConfig, "jira_prefix: PROJ", "jira_prefix: PROJ, jira: {}", 1), jira), false, "")
	if strings.Contains(got, "JIRA") {
		t.Errorf("the table has a Jira column:\n%s", got)
	}
}

func TestAPRWithoutATicketAsksJiraNothing(t *testing.T) {
	t.Parallel()
	jira := &fakeJira{branch: "main"}
	check(t, "cells", []string{"-", "-"}, ticketCells(t, ticketMachine(t, ticketConfig, jira), ""))
	check(t, "requests", nil, jira.requests)
}

// The table of gh-pr-tools does not look there either.
func TestAKeyThatIsOnlyInTheTitleDoesNotCount(t *testing.T) {
	t.Parallel()
	jira := &fakeJira{branch: "main"}
	m := ticketMachine(t, ticketConfig, jira)
	(*jira.github)[0] = strings.Replace((*jira.github)[0], "Title of 401", "PROJ-7: title of 401", 1)
	check(t, "cells", []string{"-", "-"}, ticketCells(t, m, ""))
}

// The document of todo has no tickets.
func TestTodoJSONAsksJiraNothing(t *testing.T) {
	t.Parallel()
	jira := &fakeJira{branch: "PROJ-7"}
	got := ticketMachine(t, ticketConfig, jira).run(t, "todo", "--json", "-p", "backend")
	if got.code != 0 || strings.Contains(got.stdout, "browse") {
		t.Errorf("got %+v, want a document without a ticket", got)
	}
	check(t, "requests", nil, jira.requests)
}

// The rest of the table is still of use, so a failure is one warning and no error.
func TestAFailedStatusLookupIsOneWarning(t *testing.T) {
	t.Parallel()
	const (
		missing = "prt: warning: the ticket statuses are missing: "
		tenant  = siteHost + "/_edge/tenant_info"
		fetch   = gateway + "cloud-1" + bulkFetch
	)
	for name, tt := range map[string]struct {
		answers map[string]response
		env     string
		status  string
		want    string
	}{
		"a rejected token": {
			map[string]response{fetch: {status: http.StatusUnauthorized, body: "Client must be authenticated"}},
			"", "-",
			missing + `the token from the top-level "jira" block of the config file was rejected by Jira. It may be wrong or expired, or belong to another account than the email in the config file` + "\n",
		},
		"a rejected token from the environment": {
			map[string]response{fetch: {status: http.StatusForbidden}},
			"fake-env-token", "-",
			missing + "the token from JIRA_API_TOKEN was rejected by Jira. It may be wrong or expired, or belong to another account than the email in the config file\n",
		},
		"an outage": {
			map[string]response{fetch: {status: http.StatusServiceUnavailable, body: "<html>"}},
			"", "-",
			missing + "the answer of Jira is 503 Service Unavailable\n",
		},
		// The token must not follow.
		"a redirect": {
			map[string]response{fetch: {status: http.StatusFound}},
			"", "-",
			missing + "the answer of Jira is 302 Found\n",
		},
		"no connection": {nil, "", "-", missing + "cannot reach Jira: unexpected EOF\n"},
		"a page in place of the statuses": {
			map[string]response{fetch: ok("<html>Log in</html>")},
			"", "-",
			missing + "the answer of Jira has an unknown form\n",
		},
		"an answer without a list": {
			map[string]response{fetch: ok("{}")},
			"", "-",
			missing + "the answer of Jira has an unknown form\n",
		},
		"an error about some of the tickets": {
			map[string]response{fetch: ok(strings.Replace(approvedTicket, `"issueErrors": []`, `"issueErrors": [{"id": "1", "errorMessage": "Too slow"}]`, 1))},
			"", "Approved",
			"prt: warning: some ticket statuses are missing: not every ticket could be loaded by Jira\n",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			jira := &fakeJira{branch: "PROJ-7", answers: map[string]response{tenant: ok(withCloudID)}}
			maps.Copy(jira.answers, tt.answers)
			m := ticketMachine(t, ticketConfig, jira)
			m.env["JIRA_API_TOKEN"] = tt.env
			check(t, "cells", []string{siteHost + "/browse/PROJ-7", tt.status}, ticketCells(t, m, tt.want))
			for _, request := range jira.requests {
				if !strings.HasPrefix(request.URL, siteHost) && !strings.HasPrefix(request.URL, gateway) {
					t.Errorf("a request went to %s", request.URL)
				}
			}
		})
	}
}

func TestTheWarningNamesTheTokenOfTheProfile(t *testing.T) {
	t.Parallel()
	const block = "jira: {site: https://yourorg.atlassian.net, email: you@example.com, token: fake-jira-token}"
	config := strings.Replace(strings.Replace(ticketConfig, block, "", 1), "jira_prefix: PROJ", "jira_prefix: PROJ, "+block, 1)
	jira := &fakeJira{branch: "PROJ-7", answers: map[string]response{
		siteHost + "/_edge/tenant_info": ok(`{}`), siteHost + bulkFetch: {status: http.StatusUnauthorized},
	}}
	const want = `prt: warning: the ticket statuses are missing: the token from the "jira" block of the profile was rejected by Jira. ` +
		"It may be wrong or expired, or belong to another account than the email in the config file\n"
	check(t, "cells", []string{siteHost + "/browse/PROJ-7", "-"}, ticketCells(t, ticketMachine(t, config, jira), want))
}

func TestAFailedStatusLookupDoesNotShowTheToken(t *testing.T) {
	t.Parallel()
	jira := &fakeJira{branch: "PROJ-7"}
	m := ticketMachine(t, ticketConfig, jira)
	m.http = roundTrip(func(req *http.Request) (*http.Response, error) {
		if req.Header.Get("Authorization") == "" || req.URL.Host == "api.github.com" {
			return jira.RoundTrip(req)
		}
		return nil, fmt.Errorf("the proxy does not take %q with fake-jira-token", req.Header.Get("Authorization"))
	})
	const want = "prt: warning: the ticket statuses are missing: cannot reach Jira: the proxy does not take \"Basic (token)\" with (token)\n"
	check(t, "cells", []string{siteHost + "/browse/PROJ-7", "-"}, ticketCells(t, m, want))
}

// A site that wants the cloud ID answers without an error to a request that lacks it, as
// if there was no such ticket.
func TestAFailedLookupOfTheCloudID(t *testing.T) {
	t.Parallel()
	const missing = "prt: warning: the ticket statuses are missing: cannot find out the cloud ID of the site, and Jira returned no ticket without it: "
	noTicket := `{"issues": []}`
	for name, tt := range map[string]struct {
		tenant               response // without a status, the site cannot be reached
		answer, status, want string
	}{
		"no connection":           {response{}, noTicket, "-", missing + "cannot reach Jira: unexpected EOF\n"},
		"an outage":               {response{status: http.StatusBadGateway}, noTicket, "-", missing + "the answer of Jira is 502 Bad Gateway\n"},
		"too many requests":       {response{status: http.StatusTooManyRequests}, noTicket, "-", missing + "the answer of Jira is 429 Too Many Requests\n"},
		"a page to log in":        {response{status: http.StatusFound}, noTicket, "-", missing + "the answer of Jira is 302 Found\n"},
		"no access":               {response{status: http.StatusForbidden}, noTicket, "-", missing + "the answer of Jira is 403 Forbidden\n"},
		"no cloud ID":             {response{status: http.StatusNotFound}, noTicket, "-", ""},
		"the site has the ticket": {response{}, approvedTicket, "Approved", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			jira := &fakeJira{branch: "PROJ-7", answers: map[string]response{siteHost + bulkFetch: ok(tt.answer)}}
			if tt.tenant.status != 0 {
				jira.answers[siteHost+"/_edge/tenant_info"] = tt.tenant
			}
			check(t, "cells", []string{siteHost + "/browse/PROJ-7", tt.status}, ticketCells(t, ticketMachine(t, ticketConfig, jira), tt.want))
		})
	}
}

// Jira leaves out a deleted ticket, and gives a moved one under its new key.
func TestADeletedOrMovedTicketHasNoStatus(t *testing.T) {
	t.Parallel()
	for name, answer := range map[string]string{
		"deleted": `{"issues": [], "issueErrors": []}`,
		"moved":   strings.Replace(approvedTicket, "PROJ-7", "NEW-1", 1),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			jira := &fakeJira{branch: "PROJ-7", answers: map[string]response{
				siteHost + "/_edge/tenant_info": ok(withCloudID), gateway + "cloud-1" + bulkFetch: ok(answer),
			}}
			check(t, "cells", []string{siteHost + "/browse/PROJ-7", "-"}, ticketCells(t, ticketMachine(t, ticketConfig, jira), ""))
		})
	}
}

// Other people write the branch and the names of the statuses.
func TestAnEscapeCodeInABranchOrAStatusIsNotPrinted(t *testing.T) {
	t.Parallel()
	const code = `\u001b[2J`
	jira := &fakeJira{branch: code + "/PROJ-7" + code + "-queue", answers: map[string]response{
		siteHost + "/_edge/tenant_info": ok(withCloudID),
		gateway + "cloud-1" + bulkFetch: ok(strings.Replace(approvedTicket, "Approved", "In "+code+"Progress", 1)),
	}}
	check(t, "cells", []string{siteHost + "/browse/PROJ-7", "In Progress"}, ticketCells(t, ticketMachine(t, ticketConfig, jira), ""))
}

// A command that was stopped must not look like one that has no statuses.
func TestTodoStoppedDuringTheStatusLookupPrintsNothing(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		jira := &fakeJira{branch: "PROJ-7", answers: map[string]response{siteHost + "/_edge/tenant_info": ok(withCloudID)}}
		m := ticketMachine(t, ticketConfig, jira)
		m.ctx = ctx
		m.http = roundTrip(func(req *http.Request) (*http.Response, error) {
			if !strings.HasSuffix(req.URL.Path, bulkFetch) {
				return jira.RoundTrip(req)
			}
			synctest.Wait() // until only this lookup is left
			stop()
			return nil, ctx.Err()
		})
		got := m.run(t, "todo", "-p", "backend")
		if want := (result{1, "", "prt: look up the ticket statuses: context canceled\n"}); got != want {
			t.Errorf("got %+v, want %+v", got, want)
		}
	})
}

// A Jira that hangs must not hold up the table for long.
func TestTheStatusLookupGivesUpOnAJiraThatHangs(t *testing.T) {
	t.Parallel()
	const noAnswer = "prt: warning: the ticket statuses are missing: no answer from Jira in time\n"
	for name, tt := range map[string]struct {
		hangs    []string // the ends of the addresses
		waits    time.Duration
		status   string
		warnings string
	}{
		"the cloud ID": {[]string{"/_edge/tenant_info"}, 10 * time.Second, "Approved", ""},
		"the statuses": {[]string{bulkFetch}, 20 * time.Second, "-", noAnswer},
		"both":         {[]string{"/_edge/tenant_info", bulkFetch}, 20 * time.Second, "-", noAnswer},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				jira := &fakeJira{branch: "PROJ-7", answers: map[string]response{
					siteHost + "/_edge/tenant_info": ok(`{}`), siteHost + bulkFetch: ok(approvedTicket),
				}}
				m := ticketMachine(t, ticketConfig, jira)
				m.http = roundTrip(func(req *http.Request) (*http.Response, error) {
					if slices.ContainsFunc(tt.hangs, func(end string) bool { return strings.HasSuffix(req.URL.Path, end) }) {
						<-req.Context().Done()
						return nil, req.Context().Err()
					}
					return jira.RoundTrip(req)
				})
				start := time.Now()
				check(t, "cells", []string{siteHost + "/browse/PROJ-7", tt.status}, ticketCells(t, m, tt.warnings))
				check(t, "time", tt.waits, time.Since(start))
			})
		})
	}
}
