package cli

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ek-hystax/porthole/internal/github"
	"github.com/ek-hystax/porthole/internal/review"
)

func newMineCmd(app *App) *cobra.Command {
	var watching watchFlag
	cmd := &cobra.Command{
		Use:   "mine",
		Short: "List your own open PRs",
		Long:  "List the open PRs that you have opened, oldest first, and with --include-assigned also those that are assigned to you.",
		Args:  onlyFlags,
		RunE: func(cmd *cobra.Command, _ []string) error {
			assigned, _ := cmd.Flags().GetBool("include-assigned")
			return app.list(cmd, watching, func(ctx context.Context, app *App, l listing) error {
				report, err := app.loadMine(ctx, l, assigned)
				if err != nil {
					return err
				}
				app.warnAboutMine(cmd, report)
				if l.asJSON {
					return printMineJSON(app.Stdout, report)
				}
				return newMineTable(report, l.look).Print(app.Stdout, app.tableFormat())
			})
		},
	}
	addListFlags(cmd, &watching, "show more columns: when the PR was opened, its size, and whether it can be merged")
	addDraftsFlag(cmd)
	cmd.Flags().BoolP("include-assigned", "a", false, "list the PRs that are assigned to you too")
	return cmd
}

// warnAboutMine says what may be missing or wrong in the output.
func (a *App) warnAboutMine(cmd *cobra.Command, report mineReport) {
	for _, whose := range report.moreThatAre {
		a.warn(cmd, "more than %d open PRs are %s. Only the %[1]d oldest are looked at, so newer ones may be missing", searchLimit, whose)
	}
	if cut := prsWhere(report.prs, func(pr review.PR) bool { return pr.MoreReviews }); len(cut) > 0 {
		a.warn(cmd, "only the first 100 reviews of a PR are looked at, and these have more: %s. Their approvals may be wrong", strings.Join(cut, ", "))
	}
	a.warnAboutLookups(cmd, report.prReport)
	a.warnAboutTeamCache(cmd, report.teamLookup)
	if report.teamLookup.err != nil && len(report.unsureTeamApprovals) > 0 {
		a.warn(cmd, "your teams are not known: %v", report.teamLookup.err)
	}
	a.warnAboutTeamApprovals(cmd, report.teamLookup, report.unsureTeamApprovals)
}

// mineReport is what mine prints.
type mineReport struct {
	prReport
	withAssigned bool // the PRs that are assigned to the user are there too
	// moreThatAre says which PRs GitHub has more of than were looked at, such as "yours".
	moreThatAre []string
}

// loadMine finds the open PRs that the user has opened, or also those that are assigned to
// them.
func (a *App) loadMine(ctx context.Context, l listing, assigned bool) (mineReport, error) {
	s := l.settings
	client, err := a.connectGitHub(ctx, &s)
	if err != nil {
		return mineReport{}, err
	}
	qualifiers, whose := []string{"author:@me"}, map[string]string{"author:@me": "yours", "assignee:@me": "assigned to you"}
	if assigned {
		qualifiers = append(qualifiers, "assignee:@me")
	}
	results, errs := searchAtOnce(qualifiers, func(qualifier string) (github.FoundPRs, error) {
		return client.SearchOwnPRs(ctx, s.Repo, openPRs(s, qualifier), searchLimit)
	})
	report := mineReport{withAssigned: assigned}
	var prs [][]review.PR
	for i, result := range results {
		if errs[i] != nil {
			return mineReport{}, fmt.Errorf("find the open PRs that are %s: %w", whose[qualifiers[i]], errs[i])
		}
		prs = append(prs, result.PRs)
		if result.More {
			report.moreThatAre = append(report.moreThatAre, whose[qualifiers[i]])
		}
	}
	found := foundPRs{viewer: results[0].Viewer, prs: oldestFirst(prs...)}
	if err := checkViewer(s, found.viewer); err != nil {
		return mineReport{}, err
	}
	show := prDetails{checks: true, sizes: true, tickets: inBranchOrTitle}
	if !l.asJSON {
		show = prDetails{checks: true, sizes: l.look.long, tickets: inBranch, teamApprovals: true}
		if found.teams, found.entry, err = a.loadTeams(ctx, client, s, found.viewer); err != nil {
			return mineReport{}, err
		}
	}
	report.prReport, err = a.loadDetails(ctx, client, s, found, show)
	return report, err
}

func printMineJSON(w io.Writer, report mineReport) error {
	return writeJSON(w, newDocument("mine", report.prReport, func(pr review.PR) minePRJSON { return newMinePRJSON(pr, report.prReport) }))
}
