package cli

import (
	"cmp"
	"fmt"
	"io"

	"github.com/ek-hystax/porthole/internal/review"
	"github.com/ek-hystax/porthole/internal/table"
)

// printStaleBranches prints what gh-pr-tools does: how many branches there are, an empty
// line and the table.
func printStaleBranches(w io.Writer, format table.Format, report staleBranchesReport) error {
	style := table.Green
	if len(report.stale) == 0 {
		style = table.Dim
	}
	summary := table.Cell{
		{Text: fmt.Sprint(len(report.stale)), Style: style},
		{Text: fmt.Sprintf(" of %d closed PRs still have a branch", report.scanned), Style: table.Dim},
	}
	if err := summary.PrintLine(w, format); err != nil {
		return err
	}
	if err := (table.Cell{}).PrintLine(w, format); err != nil {
		return err
	}
	return newStaleBranchesTable(report).Print(w, format)
}

func newStaleBranchesTable(report staleBranchesReport) table.Table {
	withAuthor := !report.scan.own()
	t := table.Table{Header: []string{"PR", "TITLE"}}
	if withAuthor {
		t.Header = append(t.Header, "AUTHOR")
	}
	t.Header = append(t.Header, "BRANCH", "MERGED", "CLOSED", "URL")
	for _, pr := range report.stale {
		// Two cells link to the PR, which gh-pr-tools does not do in this table.
		row := []table.Cell{{{Text: prName(pr.Number), Style: table.Green, Link: pr.URL}}, table.Text(table.Plain, shortTitle(pr.Title))}
		if withAuthor {
			// The other tables have "app/" for a deleted account, as gh has. This list does not
			// come from gh in gh-pr-tools.
			row = append(row, table.Text(table.Cyan, cmp.Or(pr.Author, deletedAccount)))
		}
		t.Rows = append(t.Rows, append(row,
			table.Text(table.Cyan, pr.Branch),
			mergedCell(pr.Merged),
			table.Text(table.Dim, review.Age(pr.ClosedAt, report.loadedAt)),
			table.Cell{{Text: pr.URL, Style: table.Dim, Link: pr.URL}},
		))
	}
	return t
}

func mergedCell(merged bool) table.Cell {
	if merged {
		return table.Text(table.Green, "yes")
	}
	return table.Text(table.Dim, noValue)
}
