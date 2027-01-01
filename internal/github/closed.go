package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/ek-hystax/porthole/internal/review"
)

// The name of a branch stays after the branch is deleted, and headRef is null then.
const closedPRsQuery = `query ClosedPRs($owner: String!, $name: String!, $search: String!, $size: Int!, $after: String) {
  repository(owner: $owner, name: $name) { nameWithOwner }
  viewer { login }
  search(query: $search, type: ISSUE, first: $size, after: $after) {
    issueCount
    pageInfo { hasNextPage endCursor }
    nodes {
      ... on PullRequest {
        number
        title
        url
        closedAt
        mergedAt
        headRefName
        headRef { id }
        author { login }
      }
    }
  }
}`

// MaxSearchResults is how many results GitHub gives for one search, over all of its pages.
const MaxSearchResults = 1000

// ClosedPRs is the result of a search for closed PRs.
type ClosedPRs struct {
	Viewer string // the login the token belongs to, which is @me in the search
	PRs    []review.ClosedPR
	// Fetched is how many results GitHub gave. It is more than are in PRs when GitHub gave one
	// of them twice.
	Fetched int
	Total   int // how many PRs GitHub has for the search, which can be more than it gave
}

// SearchClosedPRs returns the closed PRs of a repo that match a search in GitHub's search
// syntax, such as "author:@me", the most recently updated ones first. An empty search is for
// all of them. It returns up to limit PRs, and never more than MaxSearchResults. The errors
// are those of SearchPRs, and a page that fails twice is one too.
//
// A cursor is only a position in the list. When a PR that was not read yet is updated between
// two requests, it moves to the top and the others move down. The last PR of a page is then
// the first one of the next page too, and the one that moved is missing.
func (c *Client) SearchClosedPRs(ctx context.Context, repo, search string, limit int) (ClosedPRs, error) {
	limit = min(limit, MaxSearchResults)
	owner, name, _ := strings.Cut(repo, "/")
	variables := map[string]any{
		"owner": owner, "name": name, "after": nil,
		"search": strings.TrimSpace(search + " is:closed sort:updated-desc repo:" + repo + " type:pr"),
	}
	var found ClosedPRs
	listed := map[int]bool{}
	for found.Fetched < limit {
		variables["size"] = min(limit-found.Fetched, pageSize)
		data, partial, err := c.getClosedPRsPage(ctx, variables)
		if err != nil {
			return ClosedPRs{}, err
		}
		if err := c.checkSearch(repo, data.Repository.NameWithOwner, data.Viewer.Login, partial); err != nil {
			return ClosedPRs{}, err
		}
		found.Viewer, found.Total = data.Viewer.Login, data.Search.IssueCount
		for _, node := range data.Search.Nodes {
			if !listed[node.Number] {
				listed[node.Number] = true
				found.PRs = append(found.PRs, node.toClosedPR())
			}
		}
		found.Fetched += len(data.Search.Nodes)
		page := data.Search.PageInfo
		if !page.HasNextPage || len(data.Search.Nodes) == 0 {
			break
		}
		variables["after"] = page.EndCursor
	}
	return found, nil
}

// getClosedPRsPage gets one page. It tries again when GitHub did not answer in time or had an
// outage, because one such request of ten would take the whole scan away.
func (c *Client) getClosedPRsPage(ctx context.Context, variables map[string]any) (closedPRsPage, QueryErrors, error) {
	page, partial, err := c.tryClosedPRsPage(ctx, variables)
	if err != nil && mayPass(err) {
		page, partial, err = c.tryClosedPRsPage(ctx, variables)
	}
	return page, partial, err
}

func (c *Client) tryClosedPRsPage(ctx context.Context, variables map[string]any) (closedPRsPage, QueryErrors, error) {
	var page closedPRsPage
	partial, err := c.GraphQL(ctx, closedPRsQuery, variables, &page)
	return page, partial, err
}

// mayPass says whether the same request can work right after this error. It is false for a
// rate limit, and for an outage where GitHub says how long to wait.
func mayPass(err error) bool {
	if e, ok := errors.AsType[*statusError](err); ok {
		return e.status >= http.StatusInternalServerError
	}
	e, ok := errors.AsType[interface {
		error
		Timeout() bool
	}](err)
	return ok && e.Timeout()
}

// checkSearch returns an error when a search may lack PRs, or when it was not in the repo
// that it should be in. current is the name that GitHub has for the repo.
func (c *Client) checkSearch(repo, current, viewer string, partial QueryErrors) error {
	noRepo := func(e QueryError) bool {
		return e.Type == "NOT_FOUND" && len(e.Path) == 1 && e.Path[0] == "repository"
	}
	switch {
	case len(partial) > 0 && !slices.ContainsFunc(partial, noRepo):
		return fmt.Errorf("GitHub did not return every PR: %w", partial)
	case current == "":
		return fmt.Errorf("GitHub has no repo %s, or %s has no access to it", repo, c.tokenName)
	case !strings.EqualFold(current, repo):
		return fmt.Errorf("the repo %s is now %s. Change it in the config file", repo, current)
	case viewer == "":
		return fmt.Errorf("GitHub did not say who %s belongs to", c.tokenName)
	}
	return nil
}

type closedPRsPage struct {
	Repository struct {
		NameWithOwner string `json:"nameWithOwner"`
	} `json:"repository"`
	Viewer actor `json:"viewer"`
	Search struct {
		IssueCount int `json:"issueCount"`
		PageInfo   struct {
			HasNextPage bool   `json:"hasNextPage"`
			EndCursor   string `json:"endCursor"`
		} `json:"pageInfo"`
		Nodes []closedPRNode `json:"nodes"`
	} `json:"search"`
}

// closedPRNode is a closed PR as GitHub sends it.
type closedPRNode struct {
	Number      int       `json:"number"`
	Title       string    `json:"title"`
	URL         string    `json:"url"`
	ClosedAt    time.Time `json:"closedAt"`
	MergedAt    time.Time `json:"mergedAt"` // null for a PR that is not merged
	HeadRefName string    `json:"headRefName"`
	HeadRef     *struct{} `json:"headRef"` // null when the branch is deleted
	Author      actor     `json:"author"`  // null for a deleted account
}

func (n closedPRNode) toClosedPR() review.ClosedPR {
	return review.ClosedPR{
		Number:       n.Number,
		Title:        n.Title,
		URL:          n.URL,
		Branch:       n.HeadRefName,
		BranchExists: n.HeadRef != nil,
		Author:       n.Author.Login,
		ClosedAt:     n.ClosedAt,
		Merged:       !n.MergedAt.IsZero(),
	}
}
