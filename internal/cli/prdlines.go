package cli

import (
	"cmp"
	"maps"
	"slices"
	"strings"

	"github.com/ek-hystax/porthole/internal/review"
	"github.com/ek-hystax/porthole/internal/table"
)

// prdLines lays out the report as gh-pr-tools does, and makes links of the addresses of the PR
// and the ticket, which that one prints bare. Without a Jira site it has no line for the ticket.
func prdLines(report prdReport) []table.Cell {
	pr := report.pr
	label := func(text string) table.Span { return table.Span{Text: text, Style: table.Dim} }
	summary := table.Cell{
		label("author:"),
		{Text: " "},
		{Text: authorAsGhWritesIt(pr), Style: table.Cyan},
		{Text: "   "},
		label("updated:"),
		{Text: " " + review.Age(pr.UpdatedAt, report.loadedAt) + "   "},
		label("decision:"),
		{Text: " "},
	}
	// Whether the PR is a draft does not matter to who has to approve it.
	for _, span := range statusCell(review.PR{}, report.approval) {
		span.Text = strings.ToLower(span.Text)
		summary = append(summary, span)
	}
	lines := []table.Cell{
		{{Text: prName(pr.Number), Style: table.Green}, {Text: "  " + pr.Title}},
		summary,
		nil,
		{label("PR:"), {Text: " "}, {Text: pr.URL, Link: pr.URL}},
	}
	if report.hasJira {
		lines = append(lines, prdTicketLine(pr.Ticket))
	}
	lines = append(lines, table.Cell{label("Branch:"), {Text: " " + pr.Branch + " -> " + report.base}}, nil)
	if len(report.approvers) > 0 {
		lines = append(lines, table.Text(table.Plain, "Approved by:"))
		lines = append(append(lines, approverLines(report)...), nil)
	}
	if len(report.awaited) == 0 {
		return append(lines, table.Text(table.Green, "All reviewers have approved."))
	}
	lines = append(lines, table.Text(table.Plain, "Waiting on:"))
	return append(lines, awaitedLines(report)...)
}

func prdTicketLine(ticket *review.Ticket) table.Cell {
	line := table.Cell{{Text: "Jira:", Style: table.Dim}, {Text: " "}}
	if ticket == nil {
		return append(line, table.Span{Text: noValue})
	}
	line = append(line, table.Span{Text: ticket.URL, Link: ticket.URL})
	if ticket.Status != "" {
		line = append(append(line, table.Span{Text: "   "}), ticketStatusCell(ticket)...)
	}
	return line
}

func approverLines(report prdReport) []table.Cell {
	var logins []string
	for _, approver := range report.approvers {
		logins = append(logins, approver.Login)
	}
	pad := table.Padding(logins)
	var lines []table.Cell
	for _, approver := range report.approvers {
		line := table.Cell{{Text: "  "}, {Text: approver.Login, Style: table.Green}, pad(approver.Login), {Text: "  "}}
		onTeam := report.byTeams.Has(approver.Login)
		if onTeam {
			line = append(line, table.Span{Text: "(team)", Style: table.Dim})
		}
		if onTeam && approver.Stale {
			line = append(line, table.Span{Text: " "})
		}
		if approver.Stale {
			line = append(line, table.Span{Text: "(stale)", Style: table.Yellow})
		}
		lines = append(lines, append(line, table.Span{Text: "  " + telegramLink(report.handles, approver.Login)}))
	}
	return lines
}

func awaitedLines(report prdReport) []table.Cell {
	var names, reasons []string
	for _, awaited := range report.awaited {
		name, reason := awaited.Login, string(awaited.Reason)
		switch _, team, _ := strings.Cut(awaited.Team, "/"); {
		case awaited.Team == "":
		case awaited.Login == "": // the members of the team are not known
			name = awaited.Team
		default:
			reason += ":" + team
		}
		names, reasons = append(names, name), append(reasons, reason)
	}
	padName, padReason := table.Padding(names), table.Padding(reasons)
	var lines []table.Cell
	for i, awaited := range report.awaited {
		lines = append(lines, table.Cell{
			{Text: "  " + names[i]},
			padName(names[i]),
			{Text: "  "},
			{Text: reasons[i], Style: awaitedStyle(awaited.Reason)},
			padReason(reasons[i]),
			{Text: "  " + telegramLink(report.handles, awaited.Login)},
		})
	}
	return lines
}

// awaitedStyle marks those who have reviewed the PR without approving it.
func awaitedStyle(reason review.AwaitedReason) table.Style {
	switch reason {
	case review.AwaitedChangesRequested:
		return table.Red
	case review.AwaitedCommented, review.AwaitedDismissed:
		return table.Cyan
	case review.AwaitedRequested, review.AwaitedRerequested, review.AwaitedFromTeam, review.AwaitedStale:
	}
	return table.Yellow
}

// telegramLink returns where to write to someone on Telegram. The config file can have their
// login in another case than GitHub, which ignores it.
func telegramLink(handles map[string]string, login string) string {
	handle := handles[login]
	for _, name := range slices.Sorted(maps.Keys(handles)) {
		if strings.EqualFold(name, login) {
			handle = cmp.Or(handle, handles[name])
		}
	}
	if handle == "" {
		return noValue
	}
	return "https://t.me/" + handle
}
