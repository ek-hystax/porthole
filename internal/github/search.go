package github

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ek-hystax/porthole/internal/review"
)

// Only the first 100 reviews and requests of a PR are read, as gh does. After
// that the newest reviews are missing. The search type ISSUE covers PRs.
//
// A search in a repo that is not there, or that has a new name, finds nothing and
// gives no error. The field repository tells those apart from a repo without PRs.
//
// The first %s is for more fields of a PR, and the second for more of a team.
const searchPRsQuery = `query SearchPRs($owner: String!, $name: String!, $search: String!, $limit: Int!) {
  repository(owner: $owner, name: $name) { nameWithOwner }
  viewer { login }
  search(query: $search, type: ISSUE, first: $limit) {
    pageInfo { hasNextPage }
    nodes {
      ... on PullRequest {
        number
        title
        url
        isDraft
        createdAt
        updatedAt
        headRefName
        headRefOid%s
        author { __typename login }
        reviewRequests(first: 100) { nodes { requestedReviewer { ... on User { login } ... on Team { combinedSlug%s } } } }
        reviews(first: 100) { pageInfo { hasNextPage } nodes { id state submittedAt author { login } commit { oid } } }
      }
    }
  }
}`

// FoundPRs is the result of a search.
type FoundPRs struct {
	Viewer string // the login the token belongs to, which is @me in the search
	PRs    []review.PR
	More   bool // there are more PRs than the limit
}

// SearchPRs returns the PRs of a repo that match a search in GitHub's search
// syntax, such as "is:open author:@me", in the order the search asks for. It
// returns up to limit PRs, which is at most 100. A repo that GitHub does not show
// or that has a new name is an error. When GitHub reports an error beside the
// PRs, that is an error here too, because some of them may be missing.
func (c *Client) SearchPRs(ctx context.Context, repo, search string, limit int) (FoundPRs, error) {
	return c.searchPRs(ctx, fmt.Sprintf(searchPRsQuery, "", ""), repo, search, limit)
}

// SearchOwnPRs is SearchPRs for PRs that wait for the user as their owner. They also have
// their assignees, and the names of the teams whose review is asked for.
func (c *Client) SearchOwnPRs(ctx context.Context, repo, search string, limit int) (FoundPRs, error) {
	const assignees = "\n        assignees(first: 100) { nodes { login } }"
	return c.searchPRs(ctx, fmt.Sprintf(searchPRsQuery, assignees, " name"), repo, search, limit)
}

func (c *Client) searchPRs(ctx context.Context, query, repo, search string, limit int) (FoundPRs, error) {
	var data struct {
		Repository struct {
			NameWithOwner string `json:"nameWithOwner"`
		} `json:"repository"`
		Viewer actor `json:"viewer"`
		Search struct {
			PageInfo struct {
				HasNextPage bool `json:"hasNextPage"`
			} `json:"pageInfo"`
			Nodes []prNode `json:"nodes"`
		} `json:"search"`
	}
	owner, name, _ := strings.Cut(repo, "/")
	variables := map[string]any{"owner": owner, "name": name, "search": search + " repo:" + repo + " type:pr", "limit": limit}
	partial, err := c.GraphQL(ctx, query, variables, &data)
	if err != nil {
		return FoundPRs{}, err
	}
	if err := c.checkSearch(repo, data.Repository.NameWithOwner, data.Viewer.Login, partial); err != nil {
		return FoundPRs{}, err
	}
	found := FoundPRs{Viewer: data.Viewer.Login, More: data.Search.PageInfo.HasNextPage}
	for _, node := range data.Search.Nodes {
		found.PRs = append(found.PRs, node.toPR())
	}
	return found, nil
}

// checkSearch returns an error when a search may lack PRs, when it was not in the repo that it
// should be in, or when it is not known whose token it used. current is the name of the repo in
// the answer.
func (c *Client) checkSearch(repo, current, viewer string, partial QueryErrors) error {
	noRepo := func(e QueryError) bool {
		return e.Type == "NOT_FOUND" && len(e.Path) == 1 && e.Path[0] == "repository"
	}
	if len(partial) > 0 && !slices.ContainsFunc(partial, noRepo) {
		return fmt.Errorf("GitHub did not return every PR: %w", partial)
	}
	if err := c.checkRepo(repo, current, partial); err != nil {
		return err
	}
	if viewer == "" {
		return fmt.Errorf("GitHub did not say who %s belongs to", c.tokenName)
	}
	return nil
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

// prNode is a PR as GitHub sends it.
type prNode struct {
	Number      int       `json:"number"`
	Title       string    `json:"title"`
	URL         string    `json:"url"`
	IsDraft     bool      `json:"isDraft"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
	HeadRefName string    `json:"headRefName"`
	HeadRefOid  string    `json:"headRefOid"`
	Author      actor     `json:"author"` // null for a deleted account
	Assignees   struct {
		Nodes []actor `json:"nodes"`
	} `json:"assignees"`
	ReviewRequests struct {
		Nodes []struct {
			// Empty for an app.
			RequestedReviewer struct {
				Login        string `json:"login"`
				CombinedSlug string `json:"combinedSlug"` // of a team
				Name         string `json:"name"`         // of a team
			} `json:"requestedReviewer"`
		} `json:"nodes"`
	} `json:"reviewRequests"`
	Reviews struct {
		PageInfo struct {
			HasNextPage bool   `json:"hasNextPage"`
			EndCursor   string `json:"endCursor"` // only for one PR
		} `json:"pageInfo"`
		Nodes []struct {
			ID          string    `json:"id"`
			State       string    `json:"state"`
			SubmittedAt time.Time `json:"submittedAt"` // null for a draft review
			Author      actor     `json:"author"`      // null for a deleted account
			Commit      struct {
				Oid string `json:"oid"`
			} `json:"commit"` // null when the commit is gone
		} `json:"nodes"`
	} `json:"reviews"`
}

type actor struct {
	Typename string `json:"__typename"`
	Login    string `json:"login"`
}

func (n prNode) toPR() review.PR {
	pr := review.PR{
		Number:    n.Number,
		Title:     n.Title,
		URL:       n.URL,
		Branch:    n.HeadRefName,
		Author:    n.Author.Login,
		ByApp:     n.Author.Typename != "" && n.Author.Typename != "User",
		Draft:     n.IsDraft,
		CreatedAt: n.CreatedAt,
		UpdatedAt: n.UpdatedAt,
		Head:      n.HeadRefOid,

		MoreReviews: n.Reviews.PageInfo.HasNextPage,
	}
	for _, assignee := range n.Assignees.Nodes {
		pr.Assignees = append(pr.Assignees, assignee.Login)
	}
	for _, request := range n.ReviewRequests.Nodes {
		who := request.RequestedReviewer
		if asked := (review.Reviewer{Login: who.Login, Team: who.CombinedSlug, TeamName: who.Name}); asked != (review.Reviewer{}) {
			pr.Requested = append(pr.Requested, asked)
		}
	}
	for _, r := range n.Reviews.Nodes {
		pr.Reviews = append(pr.Reviews, review.Review{
			ID:          r.ID,
			Author:      r.Author.Login,
			State:       review.State(strings.ToLower(r.State)),
			SubmittedAt: r.SubmittedAt,
			Commit:      r.Commit.Oid,
		})
	}
	return pr
}
