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
		Long:  "List the open PRs that you or one of your teams are asked to review, or that you have reviewed, oldest first, with those you already approved. For now it prints only JSON.",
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
			settings := profile.Settings(config.Flags{IncludeDrafts: boolFlag(cmd, "include-drafts")}, app.Getenv)
			report, err := app.loadTodo(cmd.Context(), settings)
			if err != nil {
				return err
			}
			if report.more {
				app.warn(cmd, "more than %d open PRs involve you. Only the %[1]d oldest are looked at, so newer ones may be missing", searchLimit)
			}
			if len(report.moreOfTeams) > 0 {
				app.warn(cmd, "more than %d open PRs ask for a review of %s. Only the %[1]d oldest of each are looked at, so newer ones may be missing", searchLimit, strings.Join(report.moreOfTeams, ", "))
			}
			app.warnAboutTeams(cmd, report.teamLookup)
			if len(report.moreReviews) > 0 {
				app.warn(cmd, "only the first 100 reviews of a PR are looked at, and these have more: %s. Their approvals may be wrong, and one that you reviewed may be missing", strings.Join(report.moreReviews, ", "))
			}
			if report.threadsErr != nil {
				app.warn(cmd, "the review threads are missing: %v", report.threadsErr)
			}
			if len(report.missingThreads.prs) > 0 {
				app.warn(cmd, "GitHub did not return the review threads of %s", report.missingThreads)
			}
			if len(report.cutThreads.prs) > 0 {
				app.warn(cmd, "GitHub did not return all review threads of %s", report.cutThreads)
			}
			return printTodoJSON(app.Stdout, report)
		},
	}
	flags := cmd.Flags()
	flags.Bool("json", false, "print one JSON document")
	flags.BoolP("include-drafts", "d", false, "list draft PRs too")
	// These are for the table. They are here to be refused beside --json, and
	// hidden until there is a table.
	flags.BoolP("long", "l", false, "show more columns")
	flags.BoolP("short-links", "s", false, "show PR numbers and ticket keys in place of links")
	flags.BoolP("short-labels", "S", false, "shorten the states of review threads")
	flags.StringP("watch", "w", "", "refresh the table every `INTERVAL`")
	flags.Lookup("watch").NoOptDefVal = "5m"
	for _, name := range tableFlags {
		flags.Lookup(name).Hidden = true
	}
	return cmd
}

// tableFlags are the flags that --json cannot be combined with.
var tableFlags = []string{"long", "short-links", "short-labels", "watch"}

func checkTodoFlags(cmd *cobra.Command) error {
	if asJSON, _ := cmd.Flags().GetBool("json"); !asJSON {
		return errors.New("todo cannot print its table yet. Add --json to get the list as JSON")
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
	// threadsErr is why no PR has review threads, if the lookup failed as a whole.
	threadsErr error
	// missingThreads are the PRs that have no review threads because the lookup
	// failed for them, and cutThreads those that have only the first ones.
	missingThreads, cutThreads failedLookups
}

// failedLookups names PRs, such as "#7", and says why GitHub did not give
// something about them.
type failedLookups struct{ prs, reasons []string }

func (f *failedLookups) add(number int, reason string) {
	f.prs = append(f.prs, fmt.Sprintf("#%d", number))
	if reason != "" && !slices.Contains(f.reasons, reason) {
		f.reasons = append(f.reasons, reason)
	}
}

func (f failedLookups) String() string {
	text := strings.Join(f.prs, ", ")
	if len(f.reasons) > 0 {
		text += ": " + strings.Join(f.reasons, "; ")
	}
	return text
}

// loadTodo finds the open PRs that the user reviews.
func (a *App) loadTodo(ctx context.Context, s config.Settings) (todoReport, error) {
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
	lookup, err := a.loadTeams(ctx, client, s, viewer)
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
	var moreReviews []string
	for _, pr := range prs {
		if pr.MoreReviews {
			moreReviews = append(moreReviews, fmt.Sprintf("#%d", pr.Number))
		}
	}
	prs = slices.DeleteFunc(prs, func(pr review.PR) bool { return !pr.IsReviewer(viewer, lookup.teams) })
	slices.SortFunc(prs, func(a, b review.PR) int {
		return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.Number, b.Number))
	})
	// Without the threads the rest is still of use, so this is no reason to fail.
	failures, threadsErr := client.LoadThreads(ctx, s.Repo, prs)
	if err := ctx.Err(); err != nil {
		return todoReport{}, fmt.Errorf("look up the review threads: %w", err)
	}
	var missingThreads, cutThreads failedLookups
	for _, pr := range prs {
		reason, failed := failures[pr.Number]
		switch {
		case !failed:
		case pr.Threads == nil:
			missingThreads.add(pr.Number, reason)
		default:
			cutThreads.add(pr.Number, reason)
		}
	}
	return todoReport{
		loadedAt:  a.Now(),
		repo:      s.Repo,
		viewer:    viewer,
		threshold: s.ApprovalThreshold,
		watched:   review.NewWatchList(s.ThreadWatchUsers),
		prs:       prs,
		more:      found.More,

		moreOfTeams:    moreOfTeams,
		teamLookup:     lookup,
		moreReviews:    moreReviews,
		threadsErr:     threadsErr,
		missingThreads: missingThreads,
		cutThreads:     cutThreads,
	}, nil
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
