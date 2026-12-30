package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/ek-hystax/porthole/internal/config"
	"github.com/ek-hystax/porthole/internal/github"
	"github.com/ek-hystax/porthole/internal/review"
)

// searchLimit is how many PRs one search returns. gh-pr-tools gets this many,
// because it is the default of "gh pr list".
const searchLimit = 30

func newTodoCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "todo",
		Short: "List the open PRs that wait for your review",
		Long:  "List the open PRs that you or one of your teams are asked to review, or that you have reviewed, oldest first, with those you already approved.",
		Args: func(cmd *cobra.Command, args []string) error {
			if err := checkTodoFlags(cmd); err != nil {
				return err
			}
			return cobra.NoArgs(cmd, args)
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			file, err := app.loadConfig(cmd)
			if err != nil {
				return err
			}
			profile, err := app.pickProfile(cmd, file)
			if err != nil {
				return err
			}
			settings := profile.Settings(config.Flags{
				IncludeDrafts: boolFlag(cmd, "include-drafts"),
				ShortLinks:    boolFlag(cmd, "short-links"),
				ShortLabels:   boolFlag(cmd, "short-labels"),
			}, app.Getenv)
			asJSON, _ := cmd.Flags().GetBool("json")
			long, _ := cmd.Flags().GetBool("long")
			report, err := app.loadTodo(cmd.Context(), settings, todoDetails{table: !asJSON, long: long})
			if err != nil {
				return err
			}
			app.warnAboutTodo(cmd, report)
			if asJSON {
				return printTodoJSON(app.Stdout, report)
			}
			app.warnAboutTeamApprovals(cmd, report.teamLookup, report.unsureTeamApprovals)
			look := tableLook{long: long, shortLinks: settings.ShortLinks, shortLabels: settings.ShortLabels}
			return newTodoTable(report, look).Print(app.Stdout, app.tableFormat())
		},
	}
	flags := cmd.Flags()
	flags.Bool("json", false, "print one JSON document in place of the table")
	flags.BoolP("include-drafts", "d", false, "list draft PRs too")
	flags.BoolP("long", "l", false, "show more columns: when the PR was updated and opened, CI, its size, and whether it can be merged")
	flags.BoolP("short-links", "s", false, "show the number of a PR and the key of a ticket in place of their links")
	flags.BoolP("short-labels", "S", false, `shorten the states of review threads, such as "2 pending" to "2P"`)
	// This one is only here to be refused, and hidden until it does something.
	flags.StringP("watch", "w", "", "refresh the table every `INTERVAL`")
	flags.Lookup("watch").NoOptDefVal = "5m"
	flags.Lookup("watch").Hidden = true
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
	for _, lookup := range report.details {
		a.warnAboutDetails(cmd, lookup)
	}
	a.warnAboutStatuses(cmd, report.statuses)
	if len(report.moreChecks) > 0 {
		a.warn(cmd, "only the first 100 checks of a PR are looked at, and these have more: %s. Their CI state may be wrong", strings.Join(report.moreChecks, ", "))
	}
}

// tableFlags are the flags that --json cannot be combined with.
var tableFlags = []string{"long", "short-links", "short-labels", "watch"}

func checkTodoFlags(cmd *cobra.Command) error {
	if asJSON, _ := cmd.Flags().GetBool("json"); !asJSON {
		if cmd.Flag("watch").Changed {
			return errors.New("todo cannot refresh its table yet. Run it without --watch")
		}
		return nil
	}
	var conflicts []string
	for _, name := range tableFlags {
		// --long=false asks for nothing.
		if flag := cmd.Flag(name); flag.Changed && (flag.Value.Type() != "bool" || flag.Value.String() == "true") {
			conflicts = append(conflicts, "--"+name)
		}
	}
	if len(conflicts) > 0 {
		return fmt.Errorf("--json cannot be combined with %s", strings.Join(conflicts, ", "))
	}
	return nil
}

// boolFlag returns the value of a flag, or nil when it was not given.
func boolFlag(cmd *cobra.Command, name string) *bool {
	flag := cmd.Flag(name)
	if !flag.Changed {
		return nil
	}
	return new(flag.Value.String() == "true")
}

// todoReport is what todo prints.
type todoReport struct {
	loadedAt  time.Time
	repo      string
	viewer    string // the login of the user
	threshold int
	watched   review.WatchList
	prs       []review.PR // oldest first
	more      bool        // GitHub has more PRs that involve the user than were looked at
	// moreOfTeams names the teams that are asked by more PRs than were looked at.
	moreOfTeams []string
	teamLookup  teamLookup
	// moreReviews names the PRs, such as "#7", that have more reviews than were
	// looked at. They need not be in prs, because the user's own review can be one
	// of those that are missing.
	moreReviews []string
	details     []detailLookup
	statuses    statusLookup
	// moreChecks names the PRs that have more CI checks than were looked at.
	moreChecks []string
	// unsureTeamApprovals names the PRs that may have more approvals from the teams of
	// the user than are known. It is only set for the table.
	unsureTeamApprovals []string
	// lacks is what cannot be known about any PR. GitHub can tell everything, so it is
	// only the ticket of a PR, when the settings have no Jira site.
	lacks []capability
}

// todoDetails says what to look up beside the things that the JSON document shows.
type todoDetails struct {
	table bool // the viewed files, the tickets, and which approvals come from the teams of the user
	long  bool // with table, also the CI checks, the size and the merge state
}

// loadTodo finds the open PRs that the user reviews.
func (a *App) loadTodo(ctx context.Context, s config.Settings, show todoDetails) (todoReport, error) {
	client, err := a.connectGitHub(ctx, &s)
	if err != nil {
		return todoReport{}, err
	}
	drafts := "-is:draft "
	if s.IncludeDrafts {
		drafts = ""
	}
	search := func(qualifier string) (github.FoundPRs, error) {
		return client.SearchPRs(ctx, s.Repo, qualifier+" is:open "+drafts+"-author:@me sort:created-asc", searchLimit)
	}
	// The search of gh-pr-tools. It also finds PRs that only mention the user, or
	// are assigned to them. The rule below drops those.
	found, err := search("involves:@me")
	if err != nil {
		return todoReport{}, err
	}
	// GitHub searched as the owner of the token. The rule has to ask about the same
	// person, or it drops PRs that wait for them.
	viewer := found.Viewer
	if s.Username != "" && !strings.EqualFold(s.Username, viewer) {
		return todoReport{}, fmt.Errorf(`%s belongs to %s, but the username of the profile is %s. Use a token of %[3]s, or correct "username"`,
			tokenName(s.GitHubTokenSource), viewer, s.Username)
	}
	// The search for the user does not find a PR that asks only one of their teams.
	lookup, entry, err := a.loadTeams(ctx, client, s, viewer)
	if err != nil {
		return todoReport{}, err
	}
	ofTeams, moreOfTeams, err := searchForTeams(lookup.teams, search)
	if err != nil {
		return todoReport{}, err
	}
	// A PR can ask the user and several of their teams.
	var prs []review.PR
	listed := map[int]bool{}
	for _, pr := range slices.Concat(found.PRs, ofTeams) {
		if !listed[pr.Number] {
			listed[pr.Number] = true
			prs = append(prs, pr)
		}
	}
	moreReviews := prsWhere(prs, func(pr review.PR) bool { return pr.MoreReviews })
	prs = slices.DeleteFunc(prs, func(pr review.PR) bool { return !pr.IsReviewer(viewer, lookup.teams) })
	slices.SortFunc(prs, func(a, b review.PR) int {
		return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.Number, b.Number))
	})
	if show.table {
		setTickets(prs, s)
	}
	finishStatuses := a.startStatusLookup(ctx, s, prs)
	details, err := loadTodoDetails(ctx, client, s.Repo, prs, show)
	// GitHub is asked for the members last, so that a page of them that fails, or that
	// uses up a limit, takes nothing else away. They do not wait for Jira.
	var unsure []string
	if err == nil && show.table {
		unsure, err = completeTeams(ctx, client, prs, &lookup, entry)
	}
	statuses, stopped := finishStatuses()
	if err := cmp.Or(err, stopped); err != nil {
		return todoReport{}, err
	}
	var lacks []capability
	if s.Jira.Site == "" {
		lacks = append(lacks, tickets)
	}
	return todoReport{
		loadedAt:  a.Now(),
		repo:      s.Repo,
		viewer:    viewer,
		threshold: s.ApprovalThreshold,
		watched:   review.NewWatchList(s.ThreadWatchUsers),
		prs:       prs,
		more:      found.More,

		moreOfTeams: moreOfTeams,
		teamLookup:  lookup,
		moreReviews: moreReviews,
		details:     details,
		statuses:    statuses,
		lacks:       lacks,
		moreChecks:  prsWhere(prs, func(pr review.PR) bool { return pr.Checks != nil && pr.Checks.More }),

		unsureTeamApprovals: unsure,
	}, nil
}

// loadTodoDetails looks up what the search does not give, and stores it in the PRs. It
// asks for nothing that is not shown. The error only means that ctx is done.
func loadTodoDetails(ctx context.Context, client *github.Client, repo string, prs []review.PR, show todoDetails) ([]detailLookup, error) {
	const (
		threadsName = "review threads"
		filesName   = "viewed files"
		bothNames   = threadsName + " and " + filesName
		checksName  = "CI checks"
		sizesName   = "sizes and merge states"
	)
	hasThreads := func(pr review.PR) bool { return pr.Threads != nil }
	stopped := func(during string) error {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("look up the %s: %w", during, err)
		}
		return nil
	}
	if !show.table {
		failures, err := client.LoadThreads(ctx, repo, prs)
		return []detailLookup{newDetailLookup(threadsName, prs, failures, err, hasThreads)}, stopped(threadsName)
	}
	var lookups []detailLookup
	threads, files, err := client.LoadThreadsAndFiles(ctx, repo, prs)
	if err != nil {
		lookups = append(lookups, newDetailLookup(bothNames, prs, nil, err, hasThreads))
	} else {
		lookups = append(lookups,
			newDetailLookup(threadsName, prs, threads, nil, hasThreads),
			newDetailLookup(filesName, prs, files, nil, func(pr review.PR) bool { return pr.Files != nil }))
	}
	if err := stopped(bothNames); err != nil || !show.long {
		return lookups, err
	}
	failures, err := client.LoadChecks(ctx, repo, prs)
	lookups = append(lookups, newDetailLookup(checksName, prs, failures, err, func(pr review.PR) bool { return pr.Checks != nil }))
	if err := stopped(checksName); err != nil {
		return nil, err
	}
	failures, err = client.LoadSizeAndMerge(ctx, repo, prs)
	lookups = append(lookups, newDetailLookup(sizesName, prs, failures, err, func(pr review.PR) bool { return pr.Size != nil }))
	return lookups, stopped(sizesName)
}

func printTodoJSON(w io.Writer, report todoReport) error {
	document := todoDocument{
		SchemaVersion: schemaVersion,
		Command:       "todo",
		GeneratedAt:   report.loadedAt.UTC().Truncate(time.Second),
		Repo:          report.repo,
		Viewer:        report.viewer,
	}
	for _, pr := range report.prs {
		document.PRs = append(document.PRs, todoPRJSON{
			prJSON:          newPRJSON(pr, report.threshold, report.viewer, report.watched),
			RequestedFromMe: pr.IsRequested(report.viewer, report.teamLookup.teams),
		})
	}
	return writeJSON(w, document)
}
