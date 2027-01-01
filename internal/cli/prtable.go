package cli

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ek-hystax/porthole/internal/review"
	"github.com/ek-hystax/porthole/internal/table"
)

// tableLook is what the flags for a table ask for.
type tableLook struct{ long, shortLinks, shortLabels bool }

// capability is something about PRs that may not be known, because the code host cannot
// tell it or the settings lack what it needs.
type capability int

const (
	always capability = iota // for what is known in any case
	viewedFiles
	ciChecks
	sizes
	mergeStates
	tickets
)

// notKnown is in a cell when the lookup failed. Where gh-pr-tools goes on after a
// failure, it shows noValue, and so do these tables. A warning says what is missing
// in both cases.
const (
	notKnown = "?"
	noValue  = "-"
)

// prRow is a PR with what several of its cells need.
type prRow struct {
	review.PR
	viewer   string
	now      time.Time
	look     tableLook
	approval review.Approval
	byTeams  *review.TeamApproval // nil when it is not known
	counts   review.ThreadCounts
}

type prColumn struct {
	title string
	long  bool       // only with --long
	needs capability // without it the column is hidden
	cell  func(prRow) table.Cell
}

// newPRTable makes a table with one row for each PR of the report. It leaves out the
// columns that nobody asked for, or that nothing can fill.
func newPRTable(columns []prColumn, report prReport, look tableLook) table.Table {
	columns = slices.DeleteFunc(columns, func(c prColumn) bool {
		return c.long && !look.long || slices.Contains(report.lacks, c.needs)
	})
	var t table.Table
	for _, column := range columns {
		t.Header = append(t.Header, column.title)
	}
	for _, pr := range report.prs {
		row := prRow{
			PR: pr, viewer: report.viewer, now: report.loadedAt, look: look,
			approval: pr.Approval(report.threshold),
			counts:   pr.CountThreads(report.viewer, report.watched),
		}
		row.byTeams = row.approval.ByTeams(report.teamLookup.teams)
		cells := make([]table.Cell, len(columns))
		for i, column := range columns {
			cells[i] = column.cell(row)
		}
		t.Rows = append(t.Rows, cells)
	}
	return t
}

// threadColumns are the column for some of the threads, and one for each watched login.
func threadColumns(watched review.WatchList, count func(review.ThreadCounts) review.ThreadCount) []prColumn {
	columns := []prColumn{{title: "THREADS", cell: func(r prRow) table.Cell { return threadsCell(r.Threads, count(r.counts), r.look.shortLabels) }}}
	for i, login := range watched {
		columns = append(columns, prColumn{title: login, cell: func(r prRow) table.Cell {
			return threadsCell(r.Threads, r.counts.Watched[i], r.look.shortLabels)
		}})
	}
	return columns
}

// The columns that are the same in every table.
var (
	titleColumn        = prColumn{title: "TITLE", cell: func(r prRow) table.Cell { return table.Text(table.Plain, shortTitle(r.Title)) }}
	linkColumn         = prColumn{title: "PR", cell: func(r prRow) table.Cell { return linkCell(r.PR, r.look.shortLinks) }}
	statusColumn       = prColumn{title: "STATUS", cell: func(r prRow) table.Cell { return statusCell(r.PR, r.approval) }}
	approvalsColumn    = prColumn{title: "APPROVALS", cell: func(r prRow) table.Cell { return approvalsCell(r.approval, r.byTeams) }}
	ciColumn           = prColumn{title: "CI", needs: ciChecks, cell: func(r prRow) table.Cell { return ciCell(r.Checks) }}
	ticketColumn       = prColumn{title: "JIRA", needs: tickets, cell: func(r prRow) table.Cell { return ticketCell(r.Ticket, r.look.shortLinks) }}
	ticketStatusColumn = prColumn{title: "JIRA STATUS", needs: tickets, cell: func(r prRow) table.Cell { return ticketStatusCell(r.Ticket) }}
	ageColumn          = prColumn{title: "AGE", long: true, cell: func(r prRow) table.Cell { return table.Text(table.Dim, review.Age(r.CreatedAt, r.now)) }}
	sizeColumn         = prColumn{title: "SIZE", long: true, needs: sizes, cell: func(r prRow) table.Cell { return sizeCell(r.Size) }}
	mergeColumn        = prColumn{title: "MERGE", long: true, needs: mergeStates, cell: func(r prRow) table.Cell { return mergeCell(r.Merge) }}
)

// titleLength is how many characters of a title are shown.
const titleLength = 80

func shortTitle(title string) string {
	// Clean first, or a cut escape code would no longer look like one.
	characters := []rune(table.Clean(title))
	return string(characters[:min(len(characters), titleLength)])
}

func linkCell(pr review.PR, short bool) table.Cell {
	text := pr.URL
	if short {
		text = prName(pr.Number)
	}
	return table.Cell{{Text: text, Style: table.Linked, Link: pr.URL}}
}

// statusCell does not show the approvals of a draft, because nobody can merge it.
func statusCell(pr review.PR, approval review.Approval) table.Cell {
	switch {
	case pr.Draft:
		return table.Text(table.Dim, "Draft")
	case approval.Verdict == review.VerdictApproved:
		return table.Text(table.Green, "Approved")
	case approval.Verdict == review.VerdictApprovedStale:
		return table.Cell{{Text: "Approved", Style: table.Green}, {Text: " (stale)", Style: table.Yellow}}
	}
	return table.Text(table.Yellow, "Awaiting Approval")
}

// approvalsCell shows, such as "2/3 (team 1; stale 1)", how many people have approved
// the PR and how many have to, how many of them are on a team of the user, and how many
// of them approved an older commit. Someone can count for both. byTeams is nil when
// it is not known.
func approvalsCell(approval review.Approval, byTeams *review.TeamApproval) table.Cell {
	fresh, stale := len(approval.Approvers), len(approval.StaleApprovers)
	style := table.Dim
	if approval.Verdict != review.VerdictAwaiting {
		style = table.Green
	}
	team := notKnown
	if byTeams != nil {
		team = fmt.Sprint(len(byTeams.Approvers) + len(byTeams.StaleApprovers))
	}
	cell := table.Cell{
		{Text: fmt.Sprintf("%d/%d", fresh+stale, approval.Threshold), Style: style},
		{Text: " (team " + team, Style: table.Dim},
	}
	if byTeams != nil && byTeams.More {
		cell = append(cell, andMore)
	}
	if stale > 0 {
		cell = append(cell, table.Span{Text: "; ", Style: table.Dim}, table.Span{Text: fmt.Sprintf("stale %d", stale), Style: table.Yellow})
	}
	return append(cell, table.Span{Text: ")", Style: table.Dim})
}

// andMore goes after a number that is too small when something is missing.
var andMore = table.Span{Text: "+", Style: table.Yellow}

// threadsCell shows some of the threads of a PR, such as "3 (1 pending, 2 resolved)"
// or, with short labels, "3 (1P 2R)". A state without threads is left out.
func threadsCell(threads *review.Threads, count review.ThreadCount, short bool) table.Cell {
	total := fmt.Sprint(count.Total())
	switch {
	case threads == nil, count.Total() == 0 && !threads.More:
		return table.Text(table.Dim, noValue)
	case count.Total() == 0:
		return table.Cell{{Text: total, Style: table.Dim}, andMore}
	}
	cell := table.Cell{{Text: total, Style: table.Cyan}}
	if threads.More {
		cell = append(cell, andMore)
	}
	separator := " ("
	for _, state := range []struct {
		count int
		label string
		style table.Style
	}{
		{count.Pending, "pending", table.Red},
		{count.Answered, "answered", table.Yellow},
		{count.Resolved, "resolved", table.Green},
	} {
		if state.count == 0 {
			continue
		}
		text := fmt.Sprintf("%d %s", state.count, state.label)
		if short {
			text = fmt.Sprintf("%d%s", state.count, strings.ToUpper(state.label[:1]))
		}
		cell = append(cell, table.Span{Text: separator, Style: table.Dim}, table.Span{Text: text, Style: state.style})
		if separator = ", "; short {
			separator = " "
		}
	}
	return append(cell, table.Span{Text: ")", Style: table.Dim})
}

// waitedStyle is brighter the longer a PR waits.
func waitedStyle(waited time.Duration) table.Style {
	const day = 24 * time.Hour
	switch {
	case waited < day:
		return table.Dim
	case waited < 3*day:
		return table.Plain
	case waited < 7*day:
		return table.Yellow
	}
	return table.BoldRed
}

func ciCell(checks *review.Checks) table.Cell {
	if checks == nil {
		return table.Text(table.Yellow, notKnown)
	}
	switch state := checks.CI().State; state {
	case review.CIPass:
		return table.Text(table.Green, string(state))
	case review.CIFail:
		return table.Text(table.Red, string(state))
	case review.CIPending:
		return table.Text(table.Yellow, string(state))
	case review.CINone:
	}
	return table.Text(table.Dim, noValue)
}

func sizeCell(size *review.Size) table.Cell {
	if size == nil {
		return table.Text(table.Yellow, notKnown)
	}
	return table.Cell{
		{Text: fmt.Sprintf("%df", size.Files), Style: table.Cyan},
		{Text: " +"},
		{Text: fmt.Sprint(size.Added), Style: table.Green},
		{Text: "/"},
		{Text: fmt.Sprintf("-%d", size.Deleted), Style: table.Red},
	}
}

func mergeCell(merge *review.Merge) table.Cell {
	if merge == nil {
		return table.Text(table.Yellow, notKnown)
	}
	style := table.Dim
	switch merge.State() {
	case review.MergeConflict, review.MergeDirty, review.MergeBlocked:
		style = table.Red
	case review.MergeBehind, review.MergeUnstable:
		style = table.Yellow
	case review.MergeClean:
		style = table.Green
	}
	return table.Text(style, string(merge.State()))
}
