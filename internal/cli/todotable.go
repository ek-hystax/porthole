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

// todoRow is a PR with what several of its cells need.
type todoRow struct {
	review.PR
	viewer   string
	now      time.Time
	look     tableLook
	approval review.Approval
	byTeams  *review.TeamApproval // nil when it is not known
	counts   review.ThreadCounts
}

type todoColumn struct {
	title string
	long  bool       // only with --long
	needs capability // without it the column is hidden
	cell  func(todoRow) table.Cell
}

// newTodoTable makes the table of gh-pr-tools. Without a Jira site it leaves out the two
// Jira columns, which that one always has.
func newTodoTable(report todoReport, look tableLook) table.Table {
	columns := []todoColumn{
		{title: "TITLE", cell: func(r todoRow) table.Cell { return table.Text(table.Plain, shortTitle(r.Title)) }},
		{title: "PR", cell: func(r todoRow) table.Cell { return linkCell(r.PR, r.look.shortLinks) }},
		{title: "AUTHOR", cell: func(r todoRow) table.Cell { return table.Text(table.Cyan, authorAsGhWritesIt(r.PR)) }},
		{title: "STATUS", cell: func(r todoRow) table.Cell { return statusCell(r.PR, r.approval) }},
		{title: "MINE", cell: func(r todoRow) table.Cell { return ownReviewCell(r.ReviewState(r.viewer)) }},
		{title: "APPROVALS", cell: func(r todoRow) table.Cell { return approvalsCell(r.approval, r.byTeams) }},
		{title: "THREADS", cell: func(r todoRow) table.Cell { return threadsCell(r.Threads, r.counts.Mine, r.look.shortLabels) }},
	}
	for i, login := range report.watched {
		columns = append(columns, todoColumn{title: login, cell: func(r todoRow) table.Cell {
			return threadsCell(r.Threads, r.counts.Watched[i], r.look.shortLabels)
		}})
	}
	columns = append(columns, []todoColumn{
		{title: "VIEWED", needs: viewedFiles, cell: func(r todoRow) table.Cell { return viewedCell(r.Files) }},
		{title: "NEW CHANGES", cell: newChangesCell},
		{title: "PENDING SINCE", cell: waitingCell},
		{title: "UPDATED", long: true, cell: func(r todoRow) table.Cell { return table.Text(table.Dim, review.Age(r.UpdatedAt, r.now)) }},
		{title: "CI", long: true, needs: ciChecks, cell: func(r todoRow) table.Cell { return ciCell(r.Checks) }},
		{title: "JIRA", needs: tickets, cell: func(r todoRow) table.Cell { return ticketCell(r.Ticket, r.look.shortLinks) }},
		{title: "JIRA STATUS", needs: tickets, cell: func(r todoRow) table.Cell { return ticketStatusCell(r.Ticket) }},
		{title: "AGE", long: true, cell: func(r todoRow) table.Cell { return table.Text(table.Dim, review.Age(r.CreatedAt, r.now)) }},
		{title: "SIZE", long: true, needs: sizes, cell: func(r todoRow) table.Cell { return sizeCell(r.Size) }},
		{title: "MERGE", long: true, needs: mergeStates, cell: func(r todoRow) table.Cell { return mergeCell(r.Merge) }},
	}...)
	columns = slices.DeleteFunc(columns, func(c todoColumn) bool {
		return c.long && !look.long || slices.Contains(report.lacks, c.needs)
	})

	var t table.Table
	for _, column := range columns {
		t.Header = append(t.Header, column.title)
	}
	for _, pr := range report.prs {
		row := todoRow{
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

func ownReviewCell(state review.State) table.Cell {
	if state == "" {
		return table.Text(table.Dim, noValue)
	}
	style := table.Yellow
	switch state {
	case review.Approved:
		style = table.Green
	case review.ChangesRequested:
		style = table.Red
	case review.Commented:
		style = table.Cyan
	case review.Dismissed, review.Pending:
	}
	return table.Text(style, strings.ReplaceAll(string(state), "_", " "))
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

func viewedCell(files *review.Files) table.Cell {
	if files == nil {
		return table.Text(table.Dim, noValue)
	}
	viewed, total := fmt.Sprint(files.Viewed), fmt.Sprint(files.Total())
	if files.Viewed == files.Total() && !files.More {
		return table.Text(table.Green, viewed+"/"+total)
	}
	cell := table.Cell{{Text: viewed, Style: table.Dim}}
	if files.More {
		cell = append(cell, andMore)
	}
	return append(cell, table.Span{Text: "/", Style: table.Dim}, table.Span{Text: total, Style: table.Yellow})
}

func newChangesCell(r todoRow) table.Cell {
	if r.HasNewChanges(r.viewer) {
		return table.Text(table.Yellow, "yes")
	}
	return table.Text(table.Dim, noValue)
}

// waitingCell is brighter the longer the PR waits. When it no longer waits for the
// user, its age is no reason to hurry.
func waitingCell(r todoRow) table.Cell {
	const day = 24 * time.Hour
	since := r.WaitingSince(r.viewer)
	style := table.BoldRed
	switch waited := r.now.Sub(since); {
	case waited < day, !r.NeedsAction(r.viewer):
		style = table.Dim
	case waited < 3*day:
		style = table.Plain
	case waited < 7*day:
		style = table.Yellow
	}
	return table.Text(style, review.Age(since, r.now))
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
