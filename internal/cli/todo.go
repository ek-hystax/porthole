package cli

import (
	"context"
	"io"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ek-hystax/porthole/internal/github"
	"github.com/ek-hystax/porthole/internal/review"
)

func newTodoCmd(app *App) *cobra.Command {
	var watching watchFlag
	cmd := &cobra.Command{
		Use:   "todo",
		Short: "List the open PRs that wait for your review",
		Long:  "List the open PRs that you or one of your teams are asked to review, or that you have reviewed, oldest first, with those you already approved.",
		Args:  onlyFlags,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return app.list(cmd, watching, func(ctx context.Context, app *App, l listing) error {
				report, err := app.loadTodo(ctx, l)
				if err != nil {
					return err
				}
				app.warnAboutTodo(cmd, report)
				if l.asJSON {
					return printTodoJSON(app.Stdout, report)
				}
				app.warnAboutTeamApprovals(cmd, report.teamLookup, report.unsureTeamApprovals)
				return newTodoTable(report, l.look).Print(app.Stdout, app.tableFormat())
			})
		},
	}
	addListFlags(cmd, &watching, "show more columns: when the PR was updated and opened, CI, its size, and whether it can be merged")
	addDraftsFlag(cmd)
	return cmd
}

// warnAboutTodo says what may be missing or wrong in the table and in the document.
func (a *App) warnAboutTodo(cmd *cobra.Command, report todoReport) {
	if report.more {
		a.warn(cmd, "more than %d open PRs involve you. Only the %[1]d oldest are looked at, so newer ones may be missing", searchLimit)
	}
	if len(report.moreOfTeams) > 0 {
		a.warn(cmd, "more than %d open PRs ask for a review of %s. Only the %[1]d oldest of each are looked at, so newer ones may be missing", searchLimit, strings.Join(report.moreOfTeams, ", "))
	}
	a.warnAboutTeams(cmd, report.teamLookup)
	if len(report.moreReviews) > 0 {
		a.warn(cmd, "only the first 100 reviews of a PR are looked at, and these have more: %s. Their approvals may be wrong, and one that you reviewed may be missing", strings.Join(report.moreReviews, ", "))
	}
	a.warnAboutLookups(cmd, report.prReport)
}

// todoReport is what todo prints.
type todoReport struct {
	prReport
	more bool // GitHub has more PRs that involve the user than were looked at
	// moreOfTeams names the teams that are asked by more PRs than were looked at.
	moreOfTeams []string
	// moreReviews names the PRs, such as "#7", that have more reviews than were
	// looked at. They need not be in prs, because the user's own review can be one
	// of those that are missing.
	moreReviews []string
}

// loadTodo finds the open PRs that the user reviews.
func (a *App) loadTodo(ctx context.Context, l listing) (todoReport, error) {
	s := l.settings
	client, err := a.connectGitHub(ctx, &s)
	if err != nil {
		return todoReport{}, err
	}
	search := func(qualifier string) (github.FoundPRs, error) {
		return client.SearchPRs(ctx, s.Repo, openPRs(s, qualifier, "-author:@me"), searchLimit)
	}
	// The search of gh-pr-tools. It also finds PRs that only mention the user, or
	// are assigned to them. The rule below drops those.
	found, err := search("involves:@me")
	if err != nil {
		return todoReport{}, err
	}
	viewer := found.Viewer
	if err := checkViewer(s, viewer); err != nil {
		return todoReport{}, err
	}
	// The search for the user does not find a PR that asks only one of their teams.
	teams, entry, err := a.loadTeams(ctx, client, s, viewer)
	if err != nil {
		return todoReport{}, err
	}
	ofTeams, moreOfTeams, err := searchForTeams(teams.teams, search)
	if err != nil {
		return todoReport{}, err
	}
	prs := oldestFirst(found.PRs, ofTeams)
	moreReviews := prsWhere(prs, func(pr review.PR) bool { return pr.MoreReviews })
	prs = slices.DeleteFunc(prs, func(pr review.PR) bool { return !pr.IsReviewer(viewer, teams.teams) })
	var show prDetails
	if !l.asJSON {
		show = prDetails{files: true, checks: l.look.long, sizes: l.look.long, tickets: inBranch, teamApprovals: true}
	}
	report, err := a.loadDetails(ctx, client, s, foundPRs{viewer: viewer, prs: prs, teams: teams, entry: entry}, show)
	return todoReport{prReport: report, more: found.More, moreOfTeams: moreOfTeams, moreReviews: moreReviews}, err
}

func printTodoJSON(w io.Writer, report todoReport) error {
	return writeJSON(w, newDocument("todo", report.prReport, func(pr review.PR) todoPRJSON {
		return todoPRJSON{
			prJSON:          newPRJSON(pr, report.prReport, func(t review.Thread) bool { return t.OpenedBy(report.viewer) }),
			RequestedFromMe: pr.IsRequested(report.viewer, report.teamLookup.teams),
		}
	}))
}
