package cli

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/ek-hystax/porthole/internal/config"
	"github.com/ek-hystax/porthole/internal/github"
	"github.com/ek-hystax/porthole/internal/review"
	"github.com/ek-hystax/porthole/internal/table"
	"github.com/ek-hystax/porthole/internal/teamcache"
)

func newPrdCmd(app *App) *cobra.Command {
	watching := watchFlag{needsUnit: true}
	cmd := &cobra.Command{
		Use:   "prd PR|TICKET|LINK|BRANCH",
		Short: "Show who has approved one PR and who still has to",
		Long: `Show who has approved one PR and who still has to, with the reason and the Telegram handle of each reviewer.

The PR is given by its number, by a link to it, by the key of a ticket in its title or a link to that ticket, or by the name of its branch. By a ticket or a branch, only open PRs are found.`,
		Args: func(_ *cobra.Command, args []string) error {
			switch {
			case len(args) == 0:
				return errors.New("no PR is given. " + prRefForms)
			case len(args) > 1 && watching.on && slices.ContainsFunc(args, func(arg string) bool { return arg != "" && onlyDigits(arg) }):
				return fmt.Errorf("%d arguments are given, and prd shows one PR. An interval after --watch needs a unit, such as 10m", len(args))
			case len(args) > 1:
				return fmt.Errorf("%d arguments are given, and prd shows one PR. %s", len(args), prRefForms)
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			file, err := app.loadConfig(cmd)
			if err != nil {
				return err
			}
			profile, err := app.pickProfile(cmd, file)
			if err != nil {
				return err
			}
			s := profile.Settings(config.Flags{WatchInterval: watching.interval}, app.Getenv)
			ref, err := parsePRRef(args[0], s.Repo, s.JiraPrefix)
			if err != nil {
				return err
			}
			// A watch catches what show prints, so the question of which PR is meant goes first.
			number, err := app.findPR(cmd, s, ref)
			if err != nil {
				return err
			}
			show := func(ctx context.Context, app *App) error {
				report, err := app.loadPrd(ctx, s, number)
				if err != nil {
					return err
				}
				app.warnAboutPrd(cmd, report)
				return table.PrintLines(app.Stdout, app.tableFormat(), prdLines(report))
			}
			if watching.on {
				return app.watch(cmd, s.WatchInterval, show)
			}
			return show(cmd.Context(), app)
		},
	}
	addWatchFlag(cmd, &watching)
	return cmd
}

// ticketSearchLimit is the most that GitHub returns in one answer. Every PR that is not looked
// at could be the one that is meant.
const ticketSearchLimit = 100

// findPR returns the number of the PR that the argument is for. It searches only when the
// argument has no number.
func (a *App) findPR(cmd *cobra.Command, s config.Settings, ref prRef) (int, error) {
	if ref.number != 0 {
		return ref.number, nil
	}
	ctx := cmd.Context()
	client, err := a.connectGitHub(ctx, &s)
	if err != nil {
		return 0, err
	}
	var misses []string // what no open PR does
	if ref.ticket != "" {
		// The search also finds other keys with the same words in them.
		found, err := client.SearchPRs(ctx, s.Repo, ref.ticket+" in:title is:open", ticketSearchLimit)
		if err != nil {
			return 0, fmt.Errorf("find the PR of %s: %w", ref.ticket, err)
		}
		if found.More {
			return 0, fmt.Errorf("the search for %s is incomplete, because GitHub finds more than %d open PRs. Give the number of the PR", ref.ticket, ticketSearchLimit)
		}
		prs := slices.DeleteFunc(found.PRs, func(pr review.PR) bool { return !review.NamesTicket(pr.Title, ref.ticket) })
		slices.SortFunc(prs, func(a, b review.PR) int { return cmp.Compare(a.Number, b.Number) })
		if len(prs) > 0 {
			return a.pickPR(cmd, prs, "have the ticket "+ref.ticket+" in their title")
		}
		misses = append(misses, "has the ticket "+ref.ticket+" in its title")
	}
	if ref.branch != "" {
		prs, err := client.PRsOfBranch(ctx, s.Repo, ref.branch)
		if err != nil {
			return 0, fmt.Errorf("find the PR of the branch %q: %w", ref.branch, err)
		}
		if len(prs) > 0 {
			return a.pickPR(cmd, prs, fmt.Sprintf("are from a branch named %q", ref.branch))
		}
		if len(misses) == 0 {
			misses = append(misses, fmt.Sprintf("is from a branch named %q", ref.branch))
		} else {
			misses = append(misses, "is from a branch with that name")
		}
	}
	return 0, fmt.Errorf("no open PR %s", strings.Join(misses, ", or "))
}

// pickPR returns the number of the only PR, or of the one that the user picks. which says
// what all of them have in common. Without a terminal, more than one PR is an error.
func (a *App) pickPR(cmd *cobra.Command, prs []review.PR, which string) (int, error) {
	if len(prs) == 1 {
		return prs[0].Number, nil
	}
	var list strings.Builder
	fmt.Fprintf(&list, "%d open PRs %s:\n", len(prs), which)
	for _, pr := range prs {
		fmt.Fprintf(&list, "  %s  %s\n", prName(pr.Number), table.Clean(pr.Title))
	}
	if !a.Terminal.StdinIsTTY || !a.Terminal.StderrIsTTY {
		return 0, errors.New(list.String() + "Give the number of one of them")
	}
	// The question goes to stderr, because stdout can be a file.
	const question = "Which one? Type its number: "
	fmt.Fprintf(a.Stderr, "%s: %s%s", cmd.Root().Name(), list.String(), question)
	for input := bufio.NewReader(a.Stdin); ; {
		answer, err := input.ReadString('\n')
		answer = strings.TrimPrefix(strings.TrimSpace(answer), "#")
		for _, pr := range prs {
			if answer == fmt.Sprint(pr.Number) {
				return pr.Number, nil
			}
		}
		if err != nil {
			fmt.Fprintln(a.Stderr) // ends the line with the question
			return 0, errors.New("no PR was picked")
		}
		fmt.Fprint(a.Stderr, "That is none of them. "+question)
	}
}

// prdReport is what prd prints.
type prdReport struct {
	loadedAt  time.Time
	pr        review.PR
	base      string // the branch that the PR goes into
	approval  review.Approval
	approvers []review.Approver
	awaited   []review.Awaited
	// byTeams are the approvals from the teams of the user. It is nil when it is not known.
	byTeams  *review.TeamApproval
	handles  map[string]string // those on Telegram, by GitHub login
	hasJira  bool              // the settings have a Jira site
	statuses statusLookup
	// teamLookup has the teams of the user. It is empty when nobody has approved.
	teamLookup teamLookup
	requested  requestedTeams
}

// requestedTeams are the teams that a PR asks for a review. The user can be on them or not.
type requestedTeams struct {
	members map[string][]string // by the name of the team
	// failed has the teams whose members are not known, with the reason of each.
	failed   map[string]string
	cacheErr error // why the members cannot be cached
}

func (a *App) loadPrd(ctx context.Context, s config.Settings, number int) (prdReport, error) {
	client, err := a.connectGitHub(ctx, &s)
	if err != nil {
		return prdReport{}, err
	}
	found, err := client.PR(ctx, s.Repo, number)
	if err != nil {
		return prdReport{}, err
	}
	if err := checkViewer(s, found.Viewer); err != nil {
		return prdReport{}, err
	}
	prs := []review.PR{found.PR}
	setTickets(prs, s, inBranchOrTitle)
	finishStatuses := a.startStatusLookup(ctx, s, prs)
	report := prdReport{
		pr:       prs[0],
		base:     found.Base,
		approval: found.PR.Approval(s.ApprovalThreshold),
		handles:  s.TelegramHandles,
		hasJira:  s.Jira.Site != "",
	}
	err = a.loadReviewers(ctx, client, s, found.Viewer, &report)
	statuses, stopped := finishStatuses()
	if err := cmp.Or(err, stopped); err != nil {
		return prdReport{}, err
	}
	report.statuses, report.loadedAt = statuses, a.Now()
	return report, nil
}

// loadReviewers adds the reviewers to a report, with the teams that they are on. The error
// only means that ctx is done.
func (a *App) loadReviewers(ctx context.Context, client *github.Client, s config.Settings, viewer string, report *prdReport) error {
	if len(report.approval.Approvers)+len(report.approval.StaleApprovers) > 0 {
		lookup, entry, err := a.loadTeams(ctx, client, s, viewer)
		if err != nil {
			return err
		}
		if _, err := completeTeams(ctx, client, []review.PR{report.pr}, &lookup, entry); err != nil {
			return err
		}
		report.teamLookup = lookup
	}
	report.byTeams = report.approval.ByTeams(report.teamLookup.teams)

	requested, err := a.loadRequestedTeams(ctx, client, s, viewer, report.pr.Requested)
	if err != nil {
		return err
	}
	report.requested = requested
	report.approvers, report.awaited = report.pr.Reviewers(requested.members)
	return nil
}

// loadRequestedTeams returns the members of the teams whose review is asked for, from the
// cache when it has them. The error only means that ctx is done.
func (a *App) loadRequestedTeams(ctx context.Context, client *github.Client, s config.Settings, viewer string, reviewers []review.Reviewer) (requestedTeams, error) {
	teams := requestedTeams{members: map[string][]string{}}
	cache := teamcache.Cache{Lifetime: s.TeamCache, Now: a.Now}
	if s.TeamCache > 0 {
		cache.Dir, teams.cacheErr = teamcache.Dir(runtime.GOOS, a.Getenv)
	}
	var missing []string
	for _, reviewer := range reviewers {
		if reviewer.Team == "" {
			continue
		}
		if cache.Dir != "" {
			if members, known := cache.Members(viewer, reviewer.Team); known {
				teams.members[reviewer.Team] = members
				continue
			}
		}
		missing = append(missing, reviewer.Team)
	}
	if len(missing) == 0 {
		return requestedTeams{members: teams.members}, nil // and the cache does not matter
	}
	at := a.Now()
	found, failed := client.MembersOf(ctx, missing)
	if err := ctx.Err(); err != nil {
		return requestedTeams{}, fmt.Errorf("look up the members of the teams that are asked for a review: %w", err)
	}
	teams.failed = failed
	for team, members := range found {
		teams.members[team] = members
		if cache.Dir != "" {
			teams.cacheErr = cmp.Or(teams.cacheErr, cache.PutMembers(viewer, team, members, at))
		}
	}
	return teams, nil
}

// warnAboutPrd says what may be missing or wrong in the output.
func (a *App) warnAboutPrd(cmd *cobra.Command, report prdReport) {
	a.warnAboutStatuses(cmd, report.statuses)
	for _, team := range slices.Sorted(maps.Keys(report.requested.failed)) {
		a.warn(cmd, "the members of %s are not known, so the list has the team in place of those who still have to approve: %s", team, report.requested.failed[team])
	}
	lookup := report.teamLookup
	a.warnAboutTeamCache(cmd, lookup)
	a.warnAboutTeamApprovals(cmd, lookup, nil) // only about the cache, because the rest is about a table

	if err := report.requested.cacheErr; err != nil && lookup.cacheErr == nil { // or the user is told already
		a.warn(cmd, "the members of the teams that are asked for a review are not cached, so every run asks GitHub for them: %v. To turn the cache off, set team_cache to 0", err)
	}
	switch {
	case lookup.err != nil:
		a.warn(cmd, "your teams are not known, so no approval is marked with (team): %v", lookup.err)
	case report.byTeams != nil && report.byTeams.More:
		var reasons []string
		for _, team := range slices.Sorted(maps.Keys(lookup.missingMembers)) {
			reasons = append(reasons, fmt.Sprintf("not every member of %s is known (%s)", team, lookup.missingMembers[team]))
		}
		if lookup.teams.More {
			reasons = append(reasons, "only the first 100 of your teams are looked at")
		}
		a.warn(cmd, "an approval from one of your teams may lack its mark (team), because %s", strings.Join(reasons, "; "))
	}
}
