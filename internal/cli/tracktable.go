package cli

import (
	"fmt"
	"strings"

	"github.com/ek-hystax/porthole/internal/review"
	"github.com/ek-hystax/porthole/internal/table"
)

// newTrackTable makes the table of gh-pr-tools. Without a Jira site it leaves out the two
// Jira columns, which that one always has. Nothing in it is about the user.
func newTrackTable(report trackReport, look tableLook) table.Table {
	columns := []prColumn{
		titleColumn,
		linkColumn,
		{title: "AUTHOR", cell: func(r prRow) table.Cell { return table.Text(table.Cyan, authorInTrack(r.PR, report.named)) }},
		{title: "STATE", cell: func(r prRow) table.Cell { return stateCell(r.PR) }},
		dimWhenSettled(prColumn{title: "STATUS", cell: verdictCell}),
		dimWhenSettled(prColumn{title: "APPROVALS", cell: approvalsOfAllCell}),
	}
	// The threads of everyone who has no column.
	for _, column := range threadColumns(report.watched, func(c review.ThreadCounts) review.ThreadCount { return c.General }) {
		columns = append(columns, dimWhenSettled(column))
	}
	columns = append(columns,
		dimWhenSettled(ciColumn),
		dimWhenSettled(prColumn{title: "PENDING SINCE", cell: unchangedCell}),
		// The work on a ticket can go on after the PR is merged.
		ticketColumn,
		ticketStatusColumn,
		ageColumn,
		sizeColumn,
		prColumn{title: mergeColumn.title, long: mergeColumn.long, needs: mergeColumn.needs, cell: mergeIfOpenCell},
	)
	return newPRTable(columns, report.prReport, look)
}

// dimWhenSettled takes the colours out of a column for a PR that is merged or closed. There
// they would ask for something that nobody has to do any more.
func dimWhenSettled(column prColumn) prColumn {
	cell := column.cell
	column.cell = func(r prRow) table.Cell {
		if !r.Settled() {
			return cell(r)
		}
		var text strings.Builder
		for _, span := range cell(r) {
			text.WriteString(span.Text)
		}
		return table.Text(table.Dim, text.String())
	}
	return column
}

func stateCell(pr review.PR) table.Cell {
	switch {
	case pr.State == review.PRMerged:
		return table.Text(table.Green, "Merged")
	case pr.State == review.PRClosed:
		return table.Text(table.Red, "Closed")
	case pr.Draft:
		return table.Text(table.Dim, "Draft")
	}
	return table.Text(table.Cyan, "Open")
}

// verdictCell is the status without "Draft", which is in the column STATE.
func verdictCell(r prRow) table.Cell {
	r.Draft = false
	return statusCell(r.PR, r.approval)
}

// approvalsOfAllCell shows the approvals, such as "2/3 (stale 1)", without those of the teams
// of the user.
func approvalsOfAllCell(r prRow) table.Cell {
	fresh, stale := len(r.approval.Approvers), len(r.approval.StaleApprovers)
	style := table.Dim
	if r.approval.Verdict != review.VerdictAwaiting {
		style = table.Green
	}
	cell := table.Text(style, fmt.Sprintf("%d/%d", fresh+stale, r.approval.Threshold))
	if stale > 0 {
		cell = append(cell,
			table.Span{Text: " (", Style: table.Dim},
			table.Span{Text: fmt.Sprintf("stale %d", stale), Style: table.Yellow},
			table.Span{Text: ")", Style: table.Dim})
	}
	return cell
}

// mergeIfOpenCell shows nothing for a PR that is merged or closed. GitHub still has the last
// state for it, such as a conflict.
func mergeIfOpenCell(r prRow) table.Cell {
	if r.Settled() {
		return table.Text(table.Dim, noValue)
	}
	return mergeCell(r.Merge)
}
