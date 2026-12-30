package github

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ek-hystax/porthole/internal/review"
)

// Only the first 100 checks of the newest commit are read, as gh-pr-tools does.
const checksSelection = "headRefOid rollupCommits: commits(last: 1) { nodes { commit { statusCheckRollup { contexts(first: 100) { ...checks } } } } }"

// newCommit is why a lookup says nothing about a PR whose newest commit is no longer
// its Head. The approvals are about the older one.
const newCommit = "a new commit was pushed during the lookup"

const checksFragment = `
fragment checks on StatusCheckRollupContextConnection {
  pageInfo { hasNextPage }
  nodes {
    __typename
    ... on CheckRun { name status conclusion startedAt checkSuite { workflowRun { workflow { name } } } }
    ... on StatusContext { context state createdAt }
  }
}`

// LoadChecks looks up the CI checks of PRs that are all in one repo, and stores
// them in the PRs. GitHub is slow to answer this, so it is a lookup of its own for
// the commands that show CI. Checks from an earlier lookup are dropped in any case.
//
// The first result has the number of each PR whose lookup failed, with the reason,
// which is "" when GitHub gave none. The Checks of such a PR are nil. A PR that
// lacks only a part of its checks has failed too, because the missing one could be
// the one that decides. So has a PR whose newest commit is no longer its Head,
// because its approvals are about the older one. The error means that no PR got any
// checks.
func (c *Client) LoadChecks(ctx context.Context, repo string, prs []review.PR) (map[int]string, error) {
	return inBatches(prs, checksPerRequest, func(batch []review.PR) (map[int]string, error) {
		return c.loadChecks(ctx, repo, batch)
	})
}

func (c *Client) loadChecks(ctx context.Context, repo string, prs []review.PR) (map[int]string, error) {
	for i := range prs {
		prs[i].Checks = nil
	}
	answer, partial, err := eachPR[*prChecks](ctx, c, "Checks", repo, prs, checksSelection, checksFragment)
	if err != nil {
		return nil, err
	}
	failures := map[int]string{}
	for i, pr := range prs {
		alias := fmt.Sprintf("pr%d", pr.Number)
		reason, failed := partial.about(alias)
		found := answer[alias]
		switch {
		case failed:
		case found != nil && found.HeadRefOid != pr.Head:
			reason = newCommit
		default:
			prs[i].Checks = found.toChecks()
		}
		if prs[i].Checks == nil {
			failures[pr.Number] = reason
		}
	}
	return failures, nil
}

// prChecks is the answer for one PR.
type prChecks struct {
	HeadRefOid    string `json:"headRefOid"`
	RollupCommits struct {
		Nodes []*struct {
			Commit struct {
				// Null when the commit has no checks.
				StatusCheckRollup *struct {
					Contexts connection[*checkNode] `json:"contexts"`
				} `json:"statusCheckRollup"`
			} `json:"commit"`
		} `json:"nodes"`
	} `json:"rollupCommits"`
}

// checkNode is a CheckRun or a StatusContext, and has only the fields of that one.
type checkNode struct {
	Typename string `json:"__typename"`

	Name       string    `json:"name"`
	Status     string    `json:"status"`
	Conclusion string    `json:"conclusion"` // null until the run has ended
	StartedAt  time.Time `json:"startedAt"`
	CheckSuite struct {
		WorkflowRun struct {
			Workflow struct {
				Name string `json:"name"`
			} `json:"workflow"`
		} `json:"workflowRun"` // null for a run that is not from GitHub Actions
	} `json:"checkSuite"`

	Context   string    `json:"context"`
	State     string    `json:"state"`
	CreatedAt time.Time `json:"createdAt"`
}

// toChecks returns nil when GitHub did not find the PR, or could not give the
// newest commit, its list of checks or one of them.
func (p *prChecks) toChecks() *review.Checks {
	if p == nil || p.RollupCommits.Nodes == nil {
		return nil
	}
	checks := &review.Checks{}
	for _, newest := range p.RollupCommits.Nodes { // at most one
		if newest == nil {
			return nil
		}
		rollup := newest.Commit.StatusCheckRollup
		if rollup == nil {
			continue
		}
		if rollup.Contexts.Nodes == nil || slices.Contains(rollup.Contexts.Nodes, nil) {
			return nil
		}
		checks.More = rollup.Contexts.PageInfo.HasNextPage
		for _, node := range rollup.Contexts.Nodes {
			checks.List = append(checks.List, node.toCheck())
		}
	}
	return checks
}

func (n *checkNode) toCheck() review.Check {
	if n.Typename == "StatusContext" {
		return review.Check{Name: n.Context, StartedAt: n.CreatedAt, State: strings.ToLower(n.State)}
	}
	return review.Check{
		Workflow:   n.CheckSuite.WorkflowRun.Workflow.Name,
		Name:       n.Name,
		StartedAt:  n.StartedAt,
		Status:     strings.ToLower(n.Status),
		Conclusion: strings.ToLower(n.Conclusion),
	}
}
