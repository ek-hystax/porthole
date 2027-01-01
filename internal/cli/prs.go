package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/ek-hystax/porthole/internal/config"
	"github.com/ek-hystax/porthole/internal/github"
	"github.com/ek-hystax/porthole/internal/review"
)

// This file has what the commands that list PRs share: their flags, and the load step
// from the search on.

// addListFlags adds the flags that every command with a list of PRs has. long says what
// --long shows.
func addListFlags(cmd *cobra.Command, watching *watchFlag, long string) {
	flags := cmd.Flags()
	flags.Bool("json", false, "print one JSON document in place of the table")
	flags.BoolP("long", "l", false, long)
	flags.BoolP("short-links", "s", false, "show the number of a PR and the key of a ticket in place of their links")
	flags.BoolP("short-labels", "S", false, `shorten the states of review threads, such as "2 pending" to "2P"`)
	addWatchFlag(cmd, watching)
}

// addDraftsFlag is for the commands that leave drafts out.
func addDraftsFlag(cmd *cobra.Command) {
	cmd.Flags().BoolP("include-drafts", "d", false, "list draft PRs too")
}

// limitFlag is the value of --limit.
type limitFlag int

var countPattern = regexp.MustCompile(`^[1-9][0-9]*$`)

// Set is a part of pflag.Value. The type for numbers in pflag takes "010" for 8.
func (l *limitFlag) Set(text string) error {
	n, err := strconv.Atoi(text)
	if err != nil || !countPattern.MatchString(text) {
		return errors.New("use a number from 1 on, without zeros in front")
	}
	*l = limitFlag(n)
	return nil
}

func (l *limitFlag) String() string { return strconv.Itoa(int(*l)) }

// Type is a part of pflag.Value.
func (*limitFlag) Type() string { return "int" }

// tableFlags are the flags that --json cannot be combined with.
var tableFlags = []string{"long", "short-links", "short-labels", "watch"}

// onlyFlags is the check of the arguments for a command that takes none.
func onlyFlags(cmd *cobra.Command, args []string) error {
	if err := checkListFlags(cmd); err != nil {
		return err
	}
	return cobra.NoArgs(cmd, args)
}

func checkListFlags(cmd *cobra.Command) error {
	if asJSON, _ := cmd.Flags().GetBool("json"); !asJSON {
		return nil
	}
	var conflicts []string
	for _, name := range tableFlags {
		// --long=false asks for nothing.
		if flag := cmd.Flag(name); flag.Changed && flag.Value.String() != "false" {
			conflicts = append(conflicts, "--"+name)
		}
	}
	if len(conflicts) > 0 {
		return fmt.Errorf("--json cannot be combined with %s", strings.Join(conflicts, ", "))
	}
	return nil
}

// boolFlag returns the value of a flag, or nil when it was not given or the command has none
// of that name.
func boolFlag(cmd *cobra.Command, name string) *bool {
	flag := cmd.Flag(name)
	if flag == nil || !flag.Changed {
		return nil
	}
	return new(flag.Value.String() == "true")
}

// listing is what the settings and the flags ask a command with a list of PRs for.
type listing struct {
	settings config.Settings
	asJSON   bool
	look     tableLook
}

// list reads the settings and the flags and runs show, once or with every refresh of a
// watch. show gets an app of its own, because a watch catches what it prints.
func (a *App) list(cmd *cobra.Command, watching watchFlag, show func(context.Context, *App, listing) error) error {
	file, err := a.loadConfig(cmd)
	if err != nil {
		return err
	}
	profile, err := a.pickProfile(cmd, file)
	if err != nil {
		return err
	}
	var l listing
	l.settings = profile.Settings(config.Flags{
		IncludeDrafts: boolFlag(cmd, "include-drafts"),
		ShortLinks:    boolFlag(cmd, "short-links"),
		ShortLabels:   boolFlag(cmd, "short-labels"),
		WatchInterval: watching.interval,
	}, a.Getenv)
	l.asJSON, _ = cmd.Flags().GetBool("json")
	l.look.long, _ = cmd.Flags().GetBool("long")
	l.look.shortLinks, l.look.shortLabels = l.settings.ShortLinks, l.settings.ShortLabels
	run := func(ctx context.Context, app *App) error { return show(ctx, app, l) }
	if watching.on {
		return a.watch(cmd, l.settings.WatchInterval, run)
	}
	return run(cmd.Context(), a)
}

// searchLimit is how many PRs one search returns. gh-pr-tools gets this many,
// because it is the default of "gh pr list".
const searchLimit = 30

// searchAtOnce runs one search for each qualifier, all at the same time. GitHub refuses bursts
// of them, so there must be no more than parallelSearches.
func searchAtOnce(qualifiers []string, search func(qualifier string) (github.FoundPRs, error)) ([]github.FoundPRs, []error) {
	found, errs := make([]github.FoundPRs, len(qualifiers)), make([]error, len(qualifiers))
	var searches sync.WaitGroup
	for i, qualifier := range qualifiers {
		searches.Go(func() { found[i], errs[i] = search(qualifier) })
	}
	searches.Wait()
	return found, errs
}

// openPRs is the text of a search for open PRs, the oldest first. The first qualifier says
// what the PRs have to do with the user. more are other qualifiers.
func openPRs(s config.Settings, qualifier string, more ...string) string {
	words := []string{qualifier, "is:open"}
	if !s.IncludeDrafts {
		words = append(words, "-is:draft")
	}
	return strings.Join(append(append(words, more...), "sort:created-asc"), " ")
}

// checkViewer compares the login that GitHub searched for, which is that of the token,
// with the username of the profile. What the commands say about the user has to be about
// the same person.
func checkViewer(s config.Settings, viewer string) error {
	if s.Username != "" && !strings.EqualFold(s.Username, viewer) {
		return fmt.Errorf(`%s belongs to %s, but the username of the profile is %s. Use a token of %[3]s, or correct "username"`,
			tokenName(s.GitHubTokenSource), viewer, s.Username)
	}
	return nil
}

// oldestFirst joins the results of several searches. A PR can be in more than one.
func oldestFirst(found ...[]review.PR) []review.PR {
	var prs []review.PR
	listed := map[int]bool{}
	for _, pr := range slices.Concat(found...) {
		if !listed[pr.Number] {
			listed[pr.Number] = true
			prs = append(prs, pr)
		}
	}
	slices.SortFunc(prs, func(a, b review.PR) int {
		return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.Number, b.Number))
	})
	return prs
}

// prReport is the part of what a command prints that every list of PRs has.
type prReport struct {
	loadedAt   time.Time
	repo       string
	viewer     string // the login of the user, or empty for a table that is not about them
	threshold  int
	watched    review.WatchList
	prs        []review.PR // in the order of the output
	teamLookup teamLookup  // empty when the command does not need the teams
	details    []detailLookup
	statuses   statusLookup
	// moreChecks names the PRs that have more CI checks than were looked at.
	moreChecks []string
	// unsureTeamApprovals names the PRs that may have more approvals from the teams of
	// the user than are known. It is only set for a table.
	unsureTeamApprovals []string
	// lacks is what cannot be known about any PR. GitHub can tell everything, so it is
	// only the ticket of a PR, when the settings have no Jira site.
	lacks []capability
}

// prDetails says what to look up beside the review threads, which every command shows.
type prDetails struct {
	files         bool // how many files the user has viewed
	checks        bool
	sizes         bool // the size and the merge state
	tickets       ticketSource
	teamApprovals bool // needs the teams of the user
}

// foundPRs is what a command has when its searches are done.
type foundPRs struct {
	viewer string // the login of the user
	prs    []review.PR
	// teams are only needed for the approvals from them, and entry is where they are cached.
	teams teamLookup
	entry teamEntry
	// tickets need a status too, whether or not a PR names them.
	tickets []*review.Ticket
}

// loadDetails returns the report for the PRs that a command has found, with the details
// that the search does not give. The error only means that ctx is done.
func (a *App) loadDetails(ctx context.Context, client *github.Client, s config.Settings, found foundPRs, show prDetails) (prReport, error) {
	prs, teams := found.prs, found.teams
	setTickets(prs, s, show.tickets)
	finishStatuses := a.startStatusLookup(ctx, s, prs, found.tickets...)
	details, err := lookUpDetails(ctx, client, s.Repo, prs, show)
	// GitHub is asked for the members last, so that a page of them that fails, or that
	// uses up a limit, takes nothing else away. They do not wait for Jira.
	var unsure []string
	if err == nil && show.teamApprovals {
		unsure, err = completeTeams(ctx, client, prs, &teams, found.entry)
	}
	statuses, stopped := finishStatuses()
	if err := cmp.Or(err, stopped); err != nil {
		return prReport{}, err
	}
	var lacks []capability
	if s.Jira.Site == "" {
		lacks = append(lacks, tickets)
	}
	return prReport{
		loadedAt:   a.Now(),
		repo:       s.Repo,
		viewer:     found.viewer,
		threshold:  s.ApprovalThreshold,
		watched:    review.NewWatchList(s.ThreadWatchUsers),
		prs:        prs,
		teamLookup: teams,
		details:    details,
		statuses:   statuses,
		moreChecks: prsWhere(prs, func(pr review.PR) bool { return pr.Checks != nil && pr.Checks.More }),

		unsureTeamApprovals: unsure,

		lacks: lacks,
	}, nil
}

// lookUpDetails asks GitHub for the details and stores them in the PRs. It asks for
// nothing that is not shown. The error only means that ctx is done.
func lookUpDetails(ctx context.Context, client *github.Client, repo string, prs []review.PR, show prDetails) ([]detailLookup, error) {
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
	var lookups []detailLookup
	during := threadsName
	if show.files {
		during = bothNames
		threads, files, err := client.LoadThreadsAndFiles(ctx, repo, prs)
		if err != nil {
			lookups = append(lookups, newDetailLookup(bothNames, prs, nil, err, hasThreads))
		} else {
			lookups = append(lookups,
				newDetailLookup(threadsName, prs, threads, nil, hasThreads),
				newDetailLookup(filesName, prs, files, nil, func(pr review.PR) bool { return pr.Files != nil }))
		}
	} else {
		failures, err := client.LoadThreads(ctx, repo, prs)
		lookups = append(lookups, newDetailLookup(threadsName, prs, failures, err, hasThreads))
	}
	if err := stopped(during); err != nil {
		return nil, err
	}
	if show.checks {
		failures, err := client.LoadChecks(ctx, repo, prs)
		lookups = append(lookups, newDetailLookup(checksName, prs, failures, err, func(pr review.PR) bool { return pr.Checks != nil }))
		if err := stopped(checksName); err != nil {
			return nil, err
		}
	}
	if show.sizes {
		failures, err := client.LoadSizeAndMerge(ctx, repo, prs)
		lookups = append(lookups, newDetailLookup(sizesName, prs, failures, err, func(pr review.PR) bool { return pr.Size != nil }))
		if err := stopped(sizesName); err != nil {
			return nil, err
		}
	}
	return lookups, nil
}

// warnAboutLookups says which details may be missing or wrong.
func (a *App) warnAboutLookups(cmd *cobra.Command, report prReport) {
	for _, lookup := range report.details {
		a.warnAboutDetails(cmd, lookup)
	}
	a.warnAboutStatuses(cmd, report.statuses)
	if len(report.moreChecks) > 0 {
		a.warn(cmd, "only the first 100 checks of a PR are looked at, and these have more: %s. Their CI state may be wrong", strings.Join(report.moreChecks, ", "))
	}
}
