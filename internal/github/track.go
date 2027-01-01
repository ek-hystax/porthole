package github

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ek-hystax/porthole/internal/review"
)

// trackedPR has the fields of a PR that is listed by track. The first %s is for more of the
// author, and the second for reviewRequests.
const trackedPR = `
fragment tracked on PullRequest {
  number
  title
  url
  state
  isDraft
  createdAt
  updatedAt
  closedAt
  headRefName
  headRefOid
  author { %slogin }%s
  reviews(first: 100) { pageInfo { hasNextPage } nodes { id state submittedAt author { login } commit { oid } } }
}`

// reviewRequests asks for the people and teams whose review is asked for. The %s is for more
// kinds of them.
const reviewRequests = `
  reviewRequests(first: 100) { nodes { requestedReviewer { ... on User { login } ... on Team { combinedSlug name }%s } } }`

type trackedNode struct {
	prNode
	State    string    `json:"state"`
	ClosedAt time.Time `json:"closedAt"` // null for an open PR
}

func (n trackedNode) toPR() review.PR {
	pr := n.prNode.toPR()
	pr.State, pr.ClosedAt = review.PRState(strings.ToLower(n.State)), n.ClosedAt
	return pr
}

// openPageSize is how many PRs GitHub returns at most in one answer.
const openPageSize = 100

const openPRsQuery = `query OpenPRs($owner: String!, $name: String!, $first: Int!, $after: String) {
  viewer { login }
  repository(owner: $owner, name: $name) {
    nameWithOwner
    pullRequests(states: OPEN, orderBy: {field: CREATED_AT, direction: ASC}, first: $first, after: $after) {
      pageInfo { hasNextPage endCursor }
      nodes { ...tracked }
    }
  }
}`

// OpenPRs returns the open PRs of a repo, drafts included and the oldest first, up to the
// limit. As with SearchPRs, a repo that GitHub does not show or that has a new name is an
// error, and so is a part that GitHub could not return.
//
// withRequests says to look up whose review is asked for, with the names of the teams. That
// fails for a token that cannot read one of the teams, so only ask for what is shown.
func (c *Client) OpenPRs(ctx context.Context, repo string, limit int, withRequests bool) (FoundPRs, error) {
	requests := ""
	if withRequests {
		requests = fmt.Sprintf(reviewRequests, "")
	}
	owner, name, _ := strings.Cut(repo, "/")
	variables := map[string]any{"owner": owner, "name": name}
	var found FoundPRs
	for {
		var data struct {
			Viewer     actor `json:"viewer"`
			Repository struct {
				NameWithOwner string                  `json:"nameWithOwner"`
				PullRequests  connection[trackedNode] `json:"pullRequests"`
			} `json:"repository"`
		}
		variables["first"] = min(limit-len(found.PRs), openPageSize)
		partial, err := c.GraphQL(ctx, openPRsQuery+fmt.Sprintf(trackedPR, "__typename ", requests), variables, &data)
		if err != nil {
			return FoundPRs{}, err
		}
		if err := c.checkRepo(repo, data.Repository.NameWithOwner, partial); err != nil {
			return FoundPRs{}, err
		}
		if len(partial) > 0 {
			return FoundPRs{}, fmt.Errorf("GitHub did not return every PR: %w", partial)
		}
		for _, node := range data.Repository.PullRequests.Nodes {
			found.PRs = append(found.PRs, node.toPR())
		}
		page := data.Repository.PullRequests.PageInfo
		found.Viewer, found.More = data.Viewer.Login, page.HasNextPage
		if !page.HasNextPage || len(found.PRs) >= limit {
			return found, nil
		}
		variables["after"] = page.EndCursor
	}
}

// checkRepo returns an error for a repo that GitHub does not show or that has a new name.
// current is the name in an answer.
func (c *Client) checkRepo(repo, current string, partial QueryErrors) error {
	notFound := func(e QueryError) bool { return e.Type == "NOT_FOUND" }
	switch {
	case current == "" && len(partial) > 0 && !slices.ContainsFunc(partial, notFound):
		return fmt.Errorf("GitHub did not return the repo %s: %w", repo, partial)
	case current == "":
		return fmt.Errorf("GitHub has no repo %s, or %s has no access to it", repo, c.tokenName)
	case !strings.EqualFold(current, repo):
		return fmt.Errorf("the repo %s is now %s. Change it in the config file", repo, current)
	}
	return nil
}

// NumberedPRs is the result of asking for PRs by their numbers.
type NumberedPRs struct {
	PRs []review.PR // in the order of the numbers
	// Absent are the numbers that are no PR of the repo.
	Absent []int
	// Failed has the other PRs that GitHub reported an error about, with the reason, which
	// is "" when GitHub gave none. Such a PR may still be in PRs, without a part of it.
	Failed map[int]string
}

// PRsByNumber returns PRs in any state, with one request for each 100 of them. When one of
// several requests fails, its PRs are in Failed. The error means that all have failed, or that
// the repo has a new name. The numbers have to be from 1 to 2147483647, and none may be there
// twice. For a negative one GitHub refuses the whole request.
//
// withRequests is that of OpenPRs. The apps whose review is asked for are there too.
//
// ByApp is never set. In a PR by an app, a comment of the app can then be an answer. gh-pr-tools has the same rules for PRs that it
// gets by number, because it asks GitHub for them and not gh.
func (c *Client) PRsByNumber(ctx context.Context, repo string, numbers []int, withRequests bool) (NumberedPRs, error) {
	prs := make([]review.PR, len(numbers))
	for i, number := range numbers {
		prs[i].Number = number
	}
	requests := ""
	if withRequests {
		requests = fmt.Sprintf(reviewRequests, " ... on Bot { login } ... on Mannequin { login }")
	}
	fragment := fmt.Sprintf(trackedPR, "", requests)
	var mu sync.Mutex
	returned, absent := map[int]bool{}, map[int]bool{}
	failures, err := inBatches(prs, prsPerRequest, func(batch []review.PR) (map[int]string, error) {
		answer, partial, err := c.trackedByNumber(ctx, repo, batch, fragment)
		if err != nil {
			return nil, err
		}
		failures := map[int]string{}
		mu.Lock()
		defer mu.Unlock()
		for i, pr := range batch {
			alias := fmt.Sprintf("pr%d", pr.Number)
			notFound := func(e QueryError) bool {
				return e.Type == "NOT_FOUND" && len(e.Path) == 2 && e.Path[1] == alias
			}
			node := answer[alias]
			if node == nil && slices.ContainsFunc(partial, notFound) {
				absent[pr.Number] = true
				continue
			}
			if reason, failed := partial.about(alias); failed || node == nil {
				failures[pr.Number] = reason
			}
			if node != nil {
				// The login of a deleted account is empty here, as in a search, so a review by one
				// counts, for an approval and for requested changes. That is the rule of todo and
				// mine. gh-pr-tools leaves such a review out for a PR that it gets by number.
				batch[i], returned[pr.Number] = node.toPR(), true
			}
		}
		return failures, nil
	})
	if err != nil {
		return NumberedPRs{}, err
	}
	found := NumberedPRs{Failed: failures}
	for i, number := range numbers {
		switch {
		case returned[number]:
			found.PRs = append(found.PRs, prs[i])
		case absent[number]:
			found.Absent = append(found.Absent, number)
		}
	}
	return found, nil
}

// trackedByNumber asks for some PRs in one request. The answers have the names "pr1" for PR 1
// and so on. It is eachPR with a second field, because among the PRs there is no place for the
// name of the repo.
func (c *Client) trackedByNumber(ctx context.Context, repo string, prs []review.PR, fragment string) (map[string]*trackedNode, QueryErrors, error) {
	var query strings.Builder
	query.WriteString("query PRsByNumber($owner: String!, $name: String!) {\n  current: repository(owner: $owner, name: $name) { nameWithOwner }\n  repository(owner: $owner, name: $name) {\n")
	for _, pr := range prs {
		fmt.Fprintf(&query, "    pr%d: pullRequest(number: %[1]d) { ...tracked }\n", pr.Number)
	}
	query.WriteString("  }\n}" + fragment)
	owner, name, _ := strings.Cut(repo, "/")
	var data struct {
		Current struct {
			NameWithOwner string `json:"nameWithOwner"`
		} `json:"current"`
		Repository map[string]*trackedNode `json:"repository"`
	}
	partial, err := c.GraphQL(ctx, query.String(), map[string]any{"owner": owner, "name": name}, &data)
	if err != nil {
		return nil, nil, err
	}
	return data.Repository, partial, c.checkRepo(repo, data.Current.NameWithOwner, partial)
}

// ticketSearchLimit is how many PRs are looked at for one ticket. GitHub returns no more in
// one answer.
const ticketSearchLimit = 100

// TicketPRs are the PRs of one ticket.
type TicketPRs struct {
	Numbers []int // the oldest PR first
	More    bool  // only the first 100 PRs that GitHub found were looked at
}

// PRsOfTickets returns the PRs in any state that name a ticket, for each of the keys, with one
// request. GitHub finds the PRs that have the words of the key anywhere in the title. Of
// those, NamesTicket says which ones count, so a PR with the key only in its branch is rarely
// found. When GitHub reports an error beside the PRs, that is an error here too, because a
// ticket could look as if it had none.
func (c *Client) PRsOfTickets(ctx context.Context, repo string, keys []string) (map[string]TicketPRs, error) {
	owner, name, _ := strings.Cut(repo, "/")
	variables := map[string]any{"owner": owner, "name": name}
	var query strings.Builder
	query.WriteString("query PRsOfTickets($owner: String!, $name: String!")
	for i, key := range keys {
		fmt.Fprintf(&query, ", $search%d: String!", i)
		variables[fmt.Sprintf("search%d", i)] = fmt.Sprintf("repo:%s is:pr in:title %s", repo, key)
	}
	query.WriteString(") {\n  repository(owner: $owner, name: $name) { nameWithOwner }\n")
	for i := range keys {
		fmt.Fprintf(&query, "  t%d: search(type: ISSUE, first: %d, query: $search%[1]d) { issueCount nodes { ... on PullRequest { number title headRefName } } }\n", i, ticketSearchLimit)
	}
	query.WriteString("}")
	// The fields of the answer are the repo and the searches.
	var data map[string]struct {
		NameWithOwner string   `json:"nameWithOwner"`
		IssueCount    int      `json:"issueCount"`
		Nodes         []prNode `json:"nodes"`
	}
	partial, err := c.GraphQL(ctx, query.String(), variables, &data)
	if err != nil {
		return nil, err
	}
	if err := c.checkRepo(repo, data["repository"].NameWithOwner, partial); err != nil {
		return nil, err
	}
	if len(partial) > 0 {
		return nil, fmt.Errorf("GitHub did not return every PR: %w", partial)
	}
	found := map[string]TicketPRs{}
	for i, key := range keys {
		search := data[fmt.Sprintf("t%d", i)]
		of := TicketPRs{More: search.IssueCount > ticketSearchLimit}
		for _, node := range search.Nodes {
			if node.toPR().NamesTicket(key) {
				of.Numbers = append(of.Numbers, node.Number)
			}
		}
		slices.Sort(of.Numbers)
		found[key] = of
	}
	return found, nil
}
