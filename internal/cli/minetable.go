package cli

import (
	"github.com/ek-hystax/porthole/internal/review"
	"github.com/ek-hystax/porthole/internal/table"
)

// newMineTable makes the table of gh-pr-tools. Without a Jira site it leaves out the two
// Jira columns, which that one always has.
func newMineTable(report mineReport, look tableLook) table.Table {
	columns := []prColumn{titleColumn, linkColumn}
	if report.withAssigned {
		columns = append(columns, prColumn{title: "AUTHOR", cell: otherAuthorCell})
	}
	columns = append(columns, statusColumn)
	// The threads of everyone who has no column, the user included.
	columns = append(columns, threadColumns(report.watched, func(c review.ThreadCounts) review.ThreadCount { return c.General })...)
	columns = append(columns, []prColumn{
		{title: "PENDING SINCE", cell: unchangedCell},
		approvalsColumn,
		ciColumn,
		ticketColumn,
		ticketStatusColumn,
		ageColumn,
		sizeColumn,
		mergeColumn,
	}...)
	return newPRTable(columns, report.prReport, look)
}

// otherAuthorCell only has a login for a PR of someone else.
func otherAuthorCell(r prRow) table.Cell {
	author := authorAsGhWritesIt(r.PR)
	if author == r.viewer {
		return table.Text(table.Dim, noValue)
	}
	return table.Text(table.Cyan, author)
}

// unchangedCell says how long nothing has happened on the PR.
func unchangedCell(r prRow) table.Cell {
	return table.Text(waitedStyle(r.now.Sub(r.UpdatedAt)), review.Age(r.UpdatedAt, r.now))
}
