package parity

import (
	"encoding/json/v2"
	"errors"
	"fmt"

	"github.com/ek-hystax/porthole/internal/review"
)

// PrdSource is the command of gh-pr-tools whose document PrdCases reads.
var PrdSource = []string{"todo", "--json", "--include-drafts"}

// PrdCases returns the cases of "prd", which needs a PR of the live repo. They are for PRs in
// the document of PrdSource, one for each kind of PR that is there. Each PR is named by its
// number, because gh-pr-tools fails when a branch or a ticket leads to several. prd has no
// JSON, so its text is compared.
//
// A kind has what changes the lines of prd, as far as the document has it. It does not say
// which people and teams are asked for a review.
func PrdCases(document string) ([]Case, error) {
	var listed struct {
		PRs []struct {
			Number   int    `json:"number"`
			Title    string `json:"title"`
			Branch   string `json:"branch"`
			Approval struct {
				Decision           string   `json:"decision"`
				StaleApprovers     []string `json:"staleApprovers"`
				ChangesRequestedBy []string `json:"changesRequestedBy"`
			} `json:"approval"`
			Reviews         []any `json:"reviews"`
			RequestedFromMe bool  `json:"requestedFromMe"`
		} `json:"prs"`
	}
	if err := json.Unmarshal([]byte(document), &listed); err != nil {
		return nil, fmt.Errorf("find PRs for prd: %w", err)
	}
	if len(listed.PRs) == 0 {
		return nil, errors.New("find PRs for prd: the list of gh-pr-tools is empty")
	}
	type kind struct {
		decision                                    string
		stale, changes, reviewed, requested, ticket bool
	}
	seen := map[kind]bool{}
	tickets := review.NewTicketPattern("") // the document does not have the prefix of the profile
	var cases []Case
	for _, pr := range listed.PRs {
		k := kind{
			decision:  pr.Approval.Decision,
			stale:     len(pr.Approval.StaleApprovers) > 0,
			changes:   len(pr.Approval.ChangesRequestedBy) > 0,
			reviewed:  len(pr.Reviews) > 0,
			requested: pr.RequestedFromMe,
			ticket:    tickets.Find(pr.Branch, pr.Title) != "",
		}
		if !seen[k] {
			seen[k] = true
			cases = append(cases, Case{Args: []string{"prd", fmt.Sprint(pr.Number)}, Text: true})
		}
	}
	return cases, nil
}
