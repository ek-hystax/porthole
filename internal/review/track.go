package review

import "regexp"

// PRState says whether a PR is still open. A draft is open too.
type PRState string

// The states of a PR.
const (
	PROpen   PRState = "open"
	PRMerged PRState = "merged"
	PRClosed PRState = "closed" // without a merge
)

// Settled says that nobody has to do anything about the PR any more.
func (pr PR) Settled() bool { return pr.State == PRMerged || pr.State == PRClosed }

// NamesTicket says whether the branch or the title has the key of this ticket. The case does
// not matter. This is the rule of gh-pr-tools for the PRs of a ticket, and is wider than that
// of TicketPattern: an underscore can follow the key, and letters can too. TitleNamesTicket is
// the narrow one.
func (pr PR) NamesTicket(key string) bool {
	pattern := regexp.MustCompile(`(?i)(?:^|[^A-Z0-9])` + regexp.QuoteMeta(key) + `(?:[^0-9]|$)`)
	return pattern.MatchString(pr.Branch + " " + pr.Title)
}
