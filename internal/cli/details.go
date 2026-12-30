package cli

import (
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ek-hystax/porthole/internal/review"
)

// detailLookup says what is missing after a lookup of one detail of the PRs. The rest
// of the output is still of use without it, so a failure is no reason to stop. But
// what is missing can look like something that is not there, so the user is told.
type detailLookup struct {
	what string // in the plural, such as "review threads"
	err  error  // why no PR has it, if the lookup failed as a whole
	// missing are the PRs that do not have it because the lookup failed for them, and
	// cut those that have only a part of it, or one that GitHub reported an error about.
	missing, cut failedLookups
}

// newDetailLookup sorts the failures of a lookup, which has the PRs by number with the
// reason of each. has says whether a PR has the detail, or a part of it.
func newDetailLookup(what string, prs []review.PR, failures map[int]string, err error, has func(review.PR) bool) detailLookup {
	lookup := detailLookup{what: what, err: err}
	for _, pr := range prs {
		reason, failed := failures[pr.Number]
		switch {
		case !failed:
		case has(pr):
			lookup.cut.add(pr.Number, reason)
		default:
			lookup.missing.add(pr.Number, reason)
		}
	}
	return lookup
}

func (a *App) warnAboutDetails(cmd *cobra.Command, lookup detailLookup) {
	if lookup.err != nil {
		a.warn(cmd, "the %s are missing: %v", lookup.what, lookup.err)
	}
	if len(lookup.missing.prs) > 0 {
		a.warn(cmd, "GitHub did not return the %s of %s", lookup.what, lookup.missing)
	}
	if len(lookup.cut.prs) > 0 {
		a.warn(cmd, "some %s may be missing or wrong, because GitHub did not return everything about %s", lookup.what, lookup.cut)
	}
}

// failedLookups names PRs, such as "#7", and says why GitHub did not give
// something about them.
type failedLookups struct{ prs, reasons []string }

func (f *failedLookups) add(number int, reason string) {
	f.prs = append(f.prs, prName(number))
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

func prName(number int) string { return fmt.Sprintf("#%d", number) }

// prsWhere returns the names of the PRs that a rule applies to.
func prsWhere(prs []review.PR, applies func(review.PR) bool) []string {
	var names []string
	for _, pr := range prs {
		if applies(pr) {
			names = append(names, prName(pr.Number))
		}
	}
	return names
}
