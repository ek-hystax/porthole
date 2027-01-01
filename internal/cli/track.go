package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/ek-hystax/porthole/internal/config"
	"github.com/ek-hystax/porthole/internal/github"
	"github.com/ek-hystax/porthole/internal/jira"
	"github.com/ek-hystax/porthole/internal/review"
)

func newTrackCmd(app *App) *cobra.Command {
	watching := watchFlag{needsUnit: true}
	limit := trackLimit(50)
	cmd := &cobra.Command{
		Use:   "track [PR|TICKET]...",
		Short: "Follow a set of PRs, or all open PRs of the repo",
		Long: `Show the PRs that you name, in any state and in the order you name them. A PR is a
number or a link, and a ticket stands for every PR whose title or branch names it.
GitHub looks for a ticket in the titles, and only its first 100 hits are looked at.
In a list file, "#12" is PR 12, and "# 12" is a comment.

Without a name, the PRs are those in the "track" list of the profile. When it has none,
they are the open PRs of the repo with the drafts, oldest first.`,
		Args: func(cmd *cobra.Command, _ []string) error { return checkListFlags(cmd) },
	}
	lists := trackLists{flags: cmd.Flags()}
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return app.list(cmd, watching, func(ctx context.Context, app *App, l listing) error {
			// A watch reads the files again with every refresh.
			wanted, err := app.readWanted(cmd, l.settings, args, &lists)
			if err != nil {
				return err
			}
			report, err := app.loadTrack(ctx, l, wanted, int(limit))
			if err != nil {
				return err
			}
			app.warnAboutTrack(cmd, l, report)
			if wanted.strict && len(report.prs) == 0 && len(wanted.tickets()) == 0 {
				return errors.New("there is no PR to show")
			}
			if l.asJSON {
				return printTrackJSON(app.Stdout, report)
			}
			return newTrackTable(report, l.look).Print(app.Stdout, app.tableFormat())
		})
	}
	addListFlags(cmd, &watching, "show more columns: when the PR was opened, its size, and whether it can be merged")
	cmd.Flags().VarP(&limit, "limit", "L", "show up to `N` PRs when you name none")
	cmd.Flags().VarP(&lists, "list", "f", "read the PRs and tickets from `FILE`, one on each line, with # before a comment")
	return cmd
}

// wantedPRs is what the user wants to follow.
type wantedPRs struct {
	refs []trackRef // no two are the same
	// all asks for every open PR. It is not the same as no refs, which a list without
	// entries gives.
	all bool
	// strict says that every ref is an argument. It is a mistake when none of them leads to
	// anything. A list can be empty for a while.
	strict bool
}

func (w wantedPRs) tickets() []string {
	var keys []string
	for _, ref := range w.refs {
		if ref.ticket != "" {
			keys = append(keys, ref.ticket)
		}
	}
	return keys
}

// readWanted puts the arguments and the lists together. What is not valid in them is left
// out with a warning, so that the rest still shows.
func (a *App) readWanted(cmd *cobra.Command, s config.Settings, args []string, lists *trackLists) (wantedPRs, error) {
	wanted := wantedPRs{strict: len(args) > 0 && len(lists.given) == 0}
	texts, err := lists.insertInto(args, a.readTrackList)
	if err != nil {
		return wantedPRs{}, err
	}
	if len(args) == 0 && len(lists.given) == 0 {
		texts = s.Track
		wanted.all = len(texts) == 0
	}
	seen := map[trackRef]bool{}
	for _, text := range texts {
		ref, err := parseTrackRef(text, s)
		if err != nil {
			a.warn(cmd, "%v. It is left out", err)
			continue
		}
		if !seen[ref] {
			seen[ref] = true
			wanted.refs = append(wanted.refs, ref)
		}
	}
	if wanted.strict && len(wanted.refs) == 0 {
		return wantedPRs{}, errors.New("there is no PR or ticket to show")
	}
	return wanted, nil
}

// trackReport is what track prints.
type trackReport struct {
	prReport
	// named says that the PRs are not simply all that are open.
	named bool
	limit int
	more  bool // there are more open PRs than the limit
	// tickets are those that the user has named.
	tickets []trackedTicket
	absent  []int
	// missing and cut are PRs that GitHub reported an error about. It returned only a part of
	// those in cut.
	missing, cut failedLookups
}

// trackedTicket is a ticket that the user has named, with its PRs that are in the report.
type trackedTicket struct {
	*review.Ticket
	prs []int
	// none says that no PR was found that names the ticket, and more that some may be missing.
	none, more bool
}

// warnAboutTrack says what may be missing or wrong in the output.
func (a *App) warnAboutTrack(cmd *cobra.Command, l listing, report trackReport) {
	if report.more {
		a.warn(cmd, "%s has more than %d open PRs, and only the %[2]d oldest are shown. Use a higher --limit to see more", report.repo, report.limit)
	}
	for _, ticket := range report.tickets {
		switch {
		case ticket.more && ticket.none:
			a.warn(cmd, "GitHub finds more than 100 PRs for %s. Only 100 are looked at, and none of them names it, so its PRs may be missing", ticket.Key)
		case ticket.more:
			a.warn(cmd, "GitHub finds more than 100 PRs for %s. Only 100 are looked at, so some may be missing", ticket.Key)
		// The document says it with an empty list.
		case ticket.none && !l.asJSON:
			a.warn(cmd, "no PR names %s in its title yet", ticket.Key)
		}
	}
	for _, number := range report.absent {
		a.warn(cmd, "there is no PR %s in %s", prName(number), report.repo)
	}
	if len(report.missing.prs) > 0 {
		a.warn(cmd, "GitHub did not return %s", report.missing)
	}
	if len(report.cut.prs) > 0 {
		a.warn(cmd, "a row may be wrong, because GitHub did not return everything about %s", report.cut)
	}
	if cut := prsWhere(report.prs, func(pr review.PR) bool { return pr.MoreReviews }); len(cut) > 0 {
		a.warn(cmd, "only the first 100 reviews of a PR are looked at, and these have more: %s. Their approvals may be wrong", strings.Join(cut, ", "))
	}
	a.warnAboutLookups(cmd, report.prReport)
}

// loadTrack finds the wanted PRs.
func (a *App) loadTrack(ctx context.Context, l listing, wanted wantedPRs, limit int) (trackReport, error) {
	s := l.settings
	client, err := a.connectGitHub(ctx, &s)
	if err != nil {
		return trackReport{}, err
	}
	report := trackReport{named: !wanted.all, limit: limit}
	var found foundPRs
	if wanted.all {
		open, err := client.OpenPRs(ctx, s.Repo, limit, l.asJSON)
		if err != nil {
			return trackReport{}, fmt.Errorf("find the open PRs: %w", err)
		}
		found.viewer, found.prs, report.more = open.Viewer, oldestFirst(open.PRs), open.More
	} else if found.prs, err = report.loadNamed(ctx, client, l, wanted); err != nil {
		return trackReport{}, err
	}
	if l.asJSON {
		// Only the document says who the user is. Nothing in the table depends on it.
		if found.viewer == "" {
			if found.viewer, err = client.Viewer(ctx); err != nil {
				return trackReport{}, err
			}
		}
		if err := checkViewer(s, found.viewer); err != nil {
			return trackReport{}, err
		}
		for _, ticket := range report.tickets {
			found.tickets = append(found.tickets, ticket.Ticket)
		}
	}
	report.prReport, err = a.loadDetails(ctx, client, s, found, prDetails{checks: true, sizes: l.look.long || l.asJSON, tickets: inBranchOrTitle})
	return report, err
}

// loadNamed returns the PRs that the user has named, in that order. A ticket stands for its
// PRs, the oldest first.
func (r *trackReport) loadNamed(ctx context.Context, client *github.Client, l listing, wanted wantedPRs) ([]review.PR, error) {
	s := l.settings
	var ofTickets map[string]github.TicketPRs
	if keys := wanted.tickets(); len(keys) > 0 {
		var err error
		if ofTickets, err = client.PRsOfTickets(ctx, s.Repo, keys); err != nil {
			return nil, fmt.Errorf("find the PRs of %s: %w", strings.Join(keys, ", "), err)
		}
	}
	var numbers []int
	seen := map[int]bool{}
	for _, ref := range wanted.refs {
		named := []int{ref.number}
		if ref.ticket != "" {
			named = ofTickets[ref.ticket].Numbers
		}
		for _, number := range named {
			if !seen[number] {
				seen[number] = true
				numbers = append(numbers, number)
			}
		}
	}
	var found github.NumberedPRs
	if len(numbers) > 0 {
		var err error
		if found, err = client.PRsByNumber(ctx, s.Repo, numbers, l.asJSON); err != nil {
			return nil, fmt.Errorf("get the PRs: %w", err)
		}
	}
	got := map[int]bool{}
	for _, pr := range found.PRs {
		got[pr.Number] = true
	}
	r.absent = found.Absent
	for _, number := range numbers {
		if reason, failed := found.Failed[number]; failed && got[number] {
			r.cut.add(number, reason)
		} else if failed {
			r.missing.add(number, reason)
		}
	}
	// Without a PR there would be an empty table, as for a list that has none.
	if len(found.PRs) == 0 && len(r.missing.prs) > 0 {
		return nil, fmt.Errorf("get the PRs: GitHub did not return %s", r.missing)
	}
	for _, key := range wanted.tickets() {
		of := ofTickets[key]
		ticket := trackedTicket{Ticket: &review.Ticket{Key: key}, none: len(of.Numbers) == 0, more: of.More}
		if s.Jira.Site != "" {
			ticket.URL = jira.TicketURL(s.Jira.Site, key)
		}
		for _, number := range of.Numbers {
			if got[number] {
				ticket.prs = append(ticket.prs, number)
			}
		}
		r.tickets = append(r.tickets, ticket)
	}
	return found.PRs, nil
}

// trackDocument is what "track --json" prints.
type trackDocument struct {
	document[trackPRJSON]
	// Tickets are those that the user has named, in that order.
	Tickets []trackedTicketJSON `json:"tickets"`
}

type trackPRJSON struct {
	minePRJSON
	State    string     `json:"state"`    // "open" for a draft too
	ClosedAt *time.Time `json:"closedAt"` // also when it was merged, and null while it is open
}

type trackedTicketJSON struct {
	ticketJSON
	PRs []int `json:"prs"`
}

func printTrackJSON(w io.Writer, report trackReport) error {
	document := trackDocument{document: newDocument("track", report.prReport, func(pr review.PR) trackPRJSON {
		form := trackPRJSON{minePRJSON: newMinePRJSON(pr, report.prReport), State: string(pr.State)}
		if !pr.ClosedAt.IsZero() {
			form.ClosedAt = &pr.ClosedAt
		}
		if report.named {
			form.Author = orDeleted(pr.Author)
			for i := range form.Reviews {
				form.Reviews[i].Author = orDeleted(form.Reviews[i].Author)
			}
		}
		return form
	})}
	for _, ticket := range report.tickets {
		document.Tickets = append(document.Tickets, trackedTicketJSON{ticketJSON: *newTicketJSON(ticket.Ticket), PRs: ticket.prs})
	}
	return writeJSON(w, document)
}

// authorInTrack returns the author as gh-pr-tools prints it, with one exception. It gets only
// the PRs that nobody has named from gh, so only those have the forms of gh. For a named PR
// whose author has deleted their account, its table has "null" and its document "ghost".
// Here both have "ghost".
func authorInTrack(pr review.PR, named bool) string {
	if named {
		return orDeleted(pr.Author)
	}
	return authorAsGhWritesIt(pr)
}

func orDeleted(login string) string { return cmp.Or(login, deletedAccount) }
