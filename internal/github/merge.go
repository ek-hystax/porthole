package github

import (
	"context"
	"fmt"
	"strings"

	"github.com/ek-hystax/porthole/internal/review"
)

const sizeAndMergeSelection = "headRefOid changedFiles additions deletions mergeable mergeStateStatus"

// LoadSizeAndMerge looks up how much PRs change and whether they can be merged, and
// stores both in the PRs. All of them are in one repo. GitHub works out the second for
// each PR when it is asked, which is slow, so this is a lookup of its own. What an
// earlier lookup has stored is dropped in any case.
//
// The first result has the number of each PR whose lookup failed, with the reason,
// which is "" when GitHub gave none. Such a PR gets neither of the two. A PR whose
// newest commit is no longer its Head has failed too. The error means that no PR got
// anything.
func (c *Client) LoadSizeAndMerge(ctx context.Context, repo string, prs []review.PR) (map[int]string, error) {
	return inBatches(prs, mergesPerRequest, func(batch []review.PR) (map[int]string, error) {
		return c.loadSizeAndMerge(ctx, repo, batch)
	})
}

func (c *Client) loadSizeAndMerge(ctx context.Context, repo string, prs []review.PR) (map[int]string, error) {
	for i := range prs {
		prs[i].Size, prs[i].Merge = nil, nil
	}
	answer, partial, err := eachPR[*prSizeAndMerge](ctx, c, "SizeAndMerge", repo, prs, sizeAndMergeSelection, "")
	if err != nil {
		return nil, err
	}
	failures := map[int]string{}
	for i, pr := range prs {
		alias := fmt.Sprintf("pr%d", pr.Number)
		reason, failed := partial.about(alias)
		found := answer[alias]
		switch {
		case failed || found == nil:
			failures[pr.Number] = reason
		case found.HeadRefOid != pr.Head:
			failures[pr.Number] = newCommit
		default:
			prs[i].Size = &review.Size{Files: found.ChangedFiles, Added: found.Additions, Deleted: found.Deletions}
			prs[i].Merge = &review.Merge{Conflict: found.Mergeable == "CONFLICTING", Status: review.MergeState(strings.ToLower(found.MergeStateStatus))}
		}
	}
	return failures, nil
}

// prSizeAndMerge is the answer for one PR.
type prSizeAndMerge struct {
	HeadRefOid       string `json:"headRefOid"`
	ChangedFiles     int    `json:"changedFiles"`
	Additions        int    `json:"additions"`
	Deletions        int    `json:"deletions"`
	Mergeable        string `json:"mergeable"`
	MergeStateStatus string `json:"mergeStateStatus"` // "UNKNOWN" until GitHub has worked it out
}
