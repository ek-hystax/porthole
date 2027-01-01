package cli

import (
	"fmt"
	"strings"

	"github.com/ek-hystax/porthole/internal/review"
	"github.com/ek-hystax/porthole/internal/table"
)

// newTodoTable makes the table of gh-pr-tools. Without a Jira site it leaves out the two
// Jira columns, which that one always has.
func newTodoTable(report todoReport, look tableLook) table.Table {
	longCIColumn := ciColumn
	longCIColumn.long = true
	columns := []prColumn{
		titleColumn,
		linkColumn,
		{title: "AUTHOR", cell: func(r prRow) table.Cell { return table.Text(table.Cyan, authorAsGhWritesIt(r.PR)) }},
		statusColumn,
		{title: "MINE", cell: func(r prRow) table.Cell { return ownReviewCell(r.ReviewState(r.viewer)) }},
		approvalsColumn,
	}
	columns = append(columns, threadColumns(report.watched, func(c review.ThreadCounts) review.ThreadCount { return c.Mine })...)
	columns = append(columns, []prColumn{
		{title: "VIEWED", needs: viewedFiles, cell: func(r prRow) table.Cell { return viewedCell(r.Files) }},
		{title: "NEW CHANGES", cell: newChangesCell},
		{title: "PENDING SINCE", cell: waitingForMeCell},
		{title: "UPDATED", long: true, cell: func(r prRow) table.Cell { return table.Text(table.Dim, review.Age(r.UpdatedAt, r.now)) }},
		longCIColumn,
		ticketColumn,
		ticketStatusColumn,
		ageColumn,
		sizeColumn,
		mergeColumn,
	}...)
	return newPRTable(columns, report.prReport, look)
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

func newChangesCell(r prRow) table.Cell {
	if r.HasNewChanges(r.viewer) {
		return table.Text(table.Yellow, "yes")
	}
	return table.Text(table.Dim, noValue)
}

// waitingForMeCell says how long the PR has waited for the user. When it no longer does,
// its age is no reason to hurry.
func waitingForMeCell(r prRow) table.Cell {
	since := r.WaitingSince(r.viewer)
	style := table.Dim
	if r.NeedsAction(r.viewer) {
		style = waitedStyle(r.now.Sub(since))
	}
	return table.Text(style, review.Age(since, r.now))
}
