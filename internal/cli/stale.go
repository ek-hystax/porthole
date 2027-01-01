package cli

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"time"

	"github.com/spf13/cobra"

	"github.com/ek-hystax/porthole/internal/config"
	"github.com/ek-hystax/porthole/internal/github"
	"github.com/ek-hystax/porthole/internal/review"
)

func newStaleBranchesCmd(app *App) *cobra.Command {
	scan := closedPRScan{limit: github.MaxSearchResults}
	cmd := &cobra.Command{
		Use:   "stale-branches",
		Short: "List closed PRs whose branch still exists",
		Long:  "List the merged and closed PRs whose branch still exists, the one closed longest ago first. Without --author or --all it looks at the PRs that you have opened.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if scan.all && scan.author != "" {
				return errors.New("--author cannot be combined with --all")
			}
			file, err := app.loadConfig(cmd)
			if err != nil {
				return err
			}
			profile, err := app.pickProfile(cmd, file)
			if err != nil {
				return err
			}
			report, err := app.loadStaleBranches(cmd.Context(), profile.Settings(config.Flags{}, app.Getenv), scan)
			if err != nil {
				return err
			}
			app.warnAboutStaleBranches(cmd, report)
			return printStaleBranches(app.Stdout, app.tableFormat(), report)
		},
	}
	flags := cmd.Flags()
	flags.VarP(&scan.limit, "limit", "L", "look at no more than `N` closed PRs, the most recently updated ones")
	flags.VarP(&scan.author, "author", "a", "look at the PRs of the GitHub user `LOGIN` in place of yours, or of an app, such as app/dependabot")
	flags.BoolVar(&scan.all, "all", false, "look at the PRs of everyone")
	return cmd
}

// closedPRScan says which closed PRs to look at.
type closedPRScan struct {
	author scanAuthor // empty for the user
	all    bool       // the PRs of everyone
	limit  scanLimit
}

// own says whether the PRs are only those of the user.
func (s closedPRScan) own() bool { return !s.all && s.author == "" }

// qualifier is the part of the search that says whose PRs to look at.
func (s closedPRScan) qualifier() string {
	switch {
	case s.own():
		return "author:@me"
	case s.all:
		return ""
	}
	return "author:" + string(s.author)
}

// scanAuthor is the value of --author.
type scanAuthor string

// scanAuthorPattern keeps other words out of the search. Unlike gh-pr-tools, it lets
// through the underscore in the logins of managed users, and the hyphen at the end of some
// old ones. GitHub only finds the PRs of an app by "app/name" or "name[bot]", and not by the
// name alone.
var scanAuthorPattern = regexp.MustCompile(`^(?:(?:app/)?[A-Za-z0-9][A-Za-z0-9_-]{0,38}|[A-Za-z0-9][A-Za-z0-9_-]{0,38}\[bot\])$`)

// Set is a part of pflag.Value.
func (a *scanAuthor) Set(text string) error {
	if !scanAuthorPattern.MatchString(text) {
		return errors.New("use the login of a GitHub user, or app/NAME for an app")
	}
	*a = scanAuthor(text)
	return nil
}

func (a *scanAuthor) String() string { return string(*a) }

// Type is a part of pflag.Value.
func (*scanAuthor) Type() string { return "string" }

// scanLimit is the value of --limit.
type scanLimit int

var scanLimitPattern = regexp.MustCompile(`^[1-9][0-9]*$`)

// Set is a part of pflag.Value.
func (l *scanLimit) Set(text string) error {
	if !scanLimitPattern.MatchString(text) {
		return errors.New("use a positive number without leading zeros")
	}
	// A number that is too large becomes the largest one, which is as good as no limit.
	n, _ := strconv.Atoi(text)
	*l = scanLimit(n)
	return nil
}

func (l *scanLimit) String() string { return strconv.Itoa(int(*l)) }

// Type is a part of pflag.Value.
func (*scanLimit) Type() string { return "int" }

// staleBranchesReport is what "stale-branches" prints.
type staleBranchesReport struct {
	loadedAt time.Time
	scan     closedPRScan
	stale    []review.ClosedPR // the one closed longest ago first
	scanned  int               // how many closed PRs were looked at
	fetched  int               // how many results GitHub gave
	total    int               // how many results GitHub has
	// openAgain is how many of the results are no closed PRs any more.
	openAgain int
}

// loadStaleBranches looks for branches that still exist among the closed PRs.
func (a *App) loadStaleBranches(ctx context.Context, s config.Settings, scan closedPRScan) (staleBranchesReport, error) {
	client, err := a.connectGitHub(ctx, &s)
	if err != nil {
		return staleBranchesReport{}, err
	}
	found, err := client.SearchClosedPRs(ctx, s.Repo, scan.qualifier(), int(scan.limit))
	if err != nil {
		return staleBranchesReport{}, fmt.Errorf("find the closed PRs: %w", err)
	}
	if scan.own() {
		if err := checkViewer(s, found.Viewer); err != nil {
			return staleBranchesReport{}, err
		}
	}
	openAgain := 0
	for _, pr := range found.PRs {
		if pr.IsOpenAgain() {
			openAgain++
		}
	}
	return staleBranchesReport{
		loadedAt:  a.Now(),
		scan:      scan,
		stale:     review.StaleBranches(found.PRs),
		scanned:   len(found.PRs) - openAgain,
		fetched:   found.Fetched,
		total:     found.Total,
		openAgain: openAgain,
	}, nil
}

// warnAboutStaleBranches says when there are more closed PRs than were looked at.
func (a *App) warnAboutStaleBranches(cmd *cobra.Command, report staleBranchesReport) {
	closed := report.total - report.openAgain
	if closed <= report.scanned {
		return
	}
	reason := "GitHub did not return the others"
	switch {
	case report.fetched >= report.total:
		// It gave one PR twice in place of another.
	case report.fetched >= github.MaxSearchResults:
		reason = fmt.Sprintf("GitHub gives no more than %d results for a search", github.MaxSearchResults)
	case report.fetched == int(report.scan.limit):
		reason = "of --limit"
	}
	a.warn(cmd, "only the %d most recently updated of %d closed PRs were looked at, because %s. Older ones may be missing", report.scanned, closed, reason)
}
