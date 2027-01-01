package github

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/ek-hystax/porthole/internal/review"
)

// Of the reviews, this asks for one page after the other, as gh does for a single PR. Of those
// whose review is asked for, it gets the first 100, and no app, as the query of a search does.
const prQuery = `query PR($owner: String!, $name: String!, $number: Int!, $after: String) {
  repository(owner: $owner, name: $name) {
    nameWithOwner
    pullRequest(number: $number) {
      number
      title
      url
      isDraft
      createdAt
      updatedAt
      headRefName
      headRefOid
      baseRefName
      author { __typename login }
      reviewRequests(first: 100) { nodes { requestedReviewer { ... on User { login } ... on Team { combinedSlug } } } }
      reviews(first: 100, after: $after) { pageInfo { hasNextPage endCursor } nodes { id state submittedAt author { login } commit { oid } } }
    }
  }
  viewer { login }
}`

const prsOfBranchQuery = `query PRsOfBranch($owner: String!, $name: String!, $branch: String!) {
  repository(owner: $owner, name: $name) {
    nameWithOwner
    pullRequests(headRefName: $branch, states: OPEN, first: 100, orderBy: {field: CREATED_AT, direction: ASC}) { nodes { number title } }
  }
}`

// OnePR is one PR that was asked for by its number.
type OnePR struct {
	Viewer string // the login the token belongs to
	PR     review.PR
	Base   string // the branch that the PR goes into
}

// PR returns a PR of a repo, open or not, with all of its reviews. An error about a part of
// it is an error here, because a reviewer may be missing.
func (c *Client) PR(ctx context.Context, repo string, number int) (OnePR, error) {
	owner, name, _ := strings.Cut(repo, "/")
	variables := map[string]any{"owner": owner, "name": name, "number": number, "after": nil}
	var reviews []review.Review
	for { // GitHub ends this with the last page, and a done ctx does with an error
		var data struct {
			Repository struct {
				NameWithOwner string `json:"nameWithOwner"`
				PullRequest   *struct {
					prNode
					BaseRefName string `json:"baseRefName"`
				} `json:"pullRequest"`
			} `json:"repository"`
			Viewer actor `json:"viewer"`
		}
		partial, err := c.GraphQL(ctx, prQuery, variables, &data)
		if err != nil {
			return OnePR{}, err
		}
		if !partial.onlyNotFound() {
			return OnePR{}, fmt.Errorf("GitHub did not return everything about #%d: %w", number, partial)
		}
		if err := c.checkRepo(repo, data.Repository.NameWithOwner); err != nil {
			return OnePR{}, err
		}
		node := data.Repository.PullRequest
		switch {
		case node == nil:
			return OnePR{}, fmt.Errorf("%s has no PR #%d", repo, number)
		case data.Viewer.Login == "":
			return OnePR{}, fmt.Errorf("GitHub did not say who %s belongs to", c.tokenName)
		}
		pr := node.toPR()
		reviews = append(reviews, pr.Reviews...)
		if !pr.MoreReviews {
			pr.Reviews = reviews
			return OnePR{Viewer: data.Viewer.Login, PR: pr, Base: node.BaseRefName}, nil
		}
		variables["after"] = node.Reviews.PageInfo.EndCursor
	}
}

// PRsOfBranch returns the numbers and titles of the open PRs from a branch with exactly this
// name, the oldest first. Forks can have branches with the same name. Only the first 100 PRs
// are looked at.
func (c *Client) PRsOfBranch(ctx context.Context, repo, branch string) ([]review.PR, error) {
	var data struct {
		Repository struct {
			NameWithOwner string `json:"nameWithOwner"`
			PullRequests  connection[*struct {
				Number int    `json:"number"`
				Title  string `json:"title"`
			}] `json:"pullRequests"`
		} `json:"repository"`
	}
	owner, name, _ := strings.Cut(repo, "/")
	partial, err := c.GraphQL(ctx, prsOfBranchQuery, map[string]any{"owner": owner, "name": name, "branch": branch}, &data)
	if err != nil {
		return nil, err
	}
	if !partial.onlyNotFound() {
		return nil, fmt.Errorf("GitHub did not return every PR: %w", partial)
	}
	if err := c.checkRepo(repo, data.Repository.NameWithOwner); err != nil {
		return nil, err
	}
	nodes := data.Repository.PullRequests.Nodes
	if nodes == nil || slices.Contains(nodes, nil) {
		return nil, fmt.Errorf("GitHub did not return every PR: %w", partial) // which gives no reason
	}
	var prs []review.PR
	for _, node := range nodes {
		prs = append(prs, review.PR{Number: node.Number, Title: node.Title})
	}
	return prs, nil
}

// onlyNotFound says whether there is no error, apart from those about a repo or a PR that is
// not there. An error about a part of a PR, such as a reviewer, has a longer path.
func (e QueryErrors) onlyNotFound() bool {
	return !slices.ContainsFunc(e, func(one QueryError) bool { return one.Type != "NOT_FOUND" || len(one.Path) == 0 || len(one.Path) > 2 })
}

// checkRepo compares the repo that was asked for with the name that GitHub has for it, which
// is empty when it shows no such repo.
func (c *Client) checkRepo(asked, current string) error {
	switch {
	case current == "":
		return fmt.Errorf("GitHub has no repo %s, or %s has no access to it", asked, c.tokenName)
	case !strings.EqualFold(current, asked):
		return fmt.Errorf("the repo %s is now %s. Change it in the config file", asked, current)
	}
	return nil
}

// MembersOf returns every member of each team, also those of the teams nested in it. A name
// has the organization in it, such as "yourorg/web". The teams that GitHub does not give are
// in failures, with the reason.
func (c *Client) MembersOf(ctx context.Context, teams []string) (members map[string][]string, failures map[string]string) {
	lists, errs := make([][]string, len(teams)), make([]error, len(teams))
	free := make(chan struct{}, parallelBatches)
	var lookups sync.WaitGroup
	for i, team := range teams {
		free <- struct{}{}
		lookups.Go(func() {
			defer func() { <-free }()
			lists[i], errs[i] = c.members(ctx, team)
		})
	}
	lookups.Wait()
	members, failures = map[string][]string{}, map[string]string{}
	for i, team := range teams {
		if errs[i] != nil {
			failures[team] = errs[i].Error()
		} else {
			members[team] = lists[i]
		}
	}
	return members, failures
}
