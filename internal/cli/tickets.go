package cli

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ek-hystax/porthole/internal/config"
	"github.com/ek-hystax/porthole/internal/jira"
	"github.com/ek-hystax/porthole/internal/review"
	"github.com/ek-hystax/porthole/internal/table"
)

// ticketSource says where a command looks for the ticket of a PR.
type ticketSource int

const (
	noTickets ticketSource = iota
	// inBranch is for the tables of "todo" and "mine". A key that is only in the title
	// does not count there, as in gh-pr-tools.
	inBranch
	inBranchOrTitle
)

// setTickets stores in each PR the ticket that it names, without a status. The ticket has
// no URL when the settings have no Jira site.
func setTickets(prs []review.PR, s config.Settings, source ticketSource) {
	if source == noTickets {
		return
	}
	pattern := review.NewTicketPattern(s.JiraPrefix)
	for i, pr := range prs {
		texts := []string{pr.Branch}
		if source == inBranchOrTitle {
			texts = append(texts, pr.Title)
		}
		key := pattern.Find(texts...)
		if key == "" {
			continue
		}
		prs[i].Ticket = &review.Ticket{Key: key}
		if s.Jira.Site != "" {
			prs[i].Ticket.URL = jira.TicketURL(s.Jira.Site, key)
		}
	}
}

// startStatusLookup asks Jira for the statuses of the tickets of the PRs and of the others,
// while the caller goes on. finish waits for the answer and stores it in the tickets. Its
// error only means that ctx is done. Without a ticket or an account for Jira there is nothing to ask.
func (a *App) startStatusLookup(ctx context.Context, s config.Settings, prs []review.PR, others ...*review.Ticket) (finish func() (statusLookup, error)) {
	tickets := slices.Clone(others)
	for _, pr := range prs {
		if pr.Ticket != nil {
			tickets = append(tickets, pr.Ticket)
		}
	}
	var keys []string
	for _, ticket := range tickets {
		keys = append(keys, ticket.Key)
	}
	slices.Sort(keys)
	keys = slices.Compact(keys)
	if len(keys) == 0 || s.Jira.Site == "" || s.Jira.Email == "" || s.Jira.Token == "" {
		return func() (statusLookup, error) { return statusLookup{}, nil }
	}
	client := jira.New(jira.Options{
		Transport: a.HTTP,
		Site:      s.Jira.Site,
		Email:     s.Jira.Email,
		Token:     string(s.Jira.Token),
		TokenName: jiraTokenName(s.JiraTokenSource),
	})
	var statuses map[string]string
	var err error
	done := make(chan struct{})
	go func() {
		defer close(done)
		statuses, err = client.Statuses(ctx, keys)
	}()
	return func() (statusLookup, error) {
		<-done
		if err := ctx.Err(); err != nil {
			return statusLookup{}, fmt.Errorf("look up the ticket statuses: %w", err)
		}
		for _, ticket := range tickets {
			ticket.Status = statuses[ticket.Key]
		}
		return statusLookup{err: err, some: len(statuses) > 0}, nil
	}
}

// statusLookup is the result of asking Jira for the statuses of tickets.
type statusLookup struct {
	err  error // why some or all of the statuses are missing
	some bool  // only some are missing
}

func (a *App) warnAboutStatuses(cmd *cobra.Command, lookup statusLookup) {
	switch {
	case lookup.err == nil:
	case lookup.some:
		a.warn(cmd, "some ticket statuses are missing: %v", lookup.err)
	default:
		a.warn(cmd, "the ticket statuses are missing: %v", lookup.err)
	}
}

// jiraTokenName is what errors call the token for Jira.
func jiraTokenName(source config.TokenSource) string {
	switch source {
	case config.TokenFromEnvironment:
		return "the token from JIRA_API_TOKEN"
	case config.TokenFromProfile:
		return `the token from the "jira" block of the profile`
	case config.TokenFromConfig:
		return `the token from the top-level "jira" block of the config file`
	case config.TokenFromGH: // which has none for Jira
	}
	return "the token"
}

func ticketCell(ticket *review.Ticket, short bool) table.Cell {
	if ticket == nil {
		return table.Text(table.Dim, noValue)
	}
	text := ticket.URL
	if short {
		text = ticket.Key
	}
	return table.Cell{{Text: text, Style: table.Linked, Link: ticket.URL}}
}

// ticketStatusCell marks the statuses that gh-pr-tools marks. Each Jira project makes up
// its own, so most of them look the same.
func ticketStatusCell(ticket *review.Ticket) table.Cell {
	if ticket == nil || ticket.Status == "" {
		return table.Text(table.Dim, noValue)
	}
	style := table.Dim
	switch strings.ToLower(ticket.Status) {
	case "approved":
		style = table.Green
	case "review":
		style = table.Yellow
	case "merge":
		style = table.Cyan // as the author
	}
	return table.Text(style, ticket.Status)
}
