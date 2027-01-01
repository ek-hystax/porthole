package github

import (
	"slices"
	"sync"

	"github.com/ek-hystax/porthole/internal/review"
)

// GitHub stops a request after about 10 seconds, and then no PR in it has an answer.
// It works out the merge state of each PR when it is asked. In a large repo that took
// up to 10 seconds for 30 PRs and failed for 60. The checks took 4 seconds for 60 PRs
// and failed for 90.
const (
	checksPerRequest = 30
	mergesPerRequest = 10
	// prsPerRequest is for the other lookups. GitHub refused a request for 400 PRs because of
	// what it costs, and 300 worked.
	prsPerRequest = 100
	// parallelBatches is low, because GitHub refuses bursts of slow requests.
	parallelBatches = 3
)

// inBatches runs a lookup for a few PRs at a time. When it fails for one batch, only
// the PRs in that one have failed. The error means that every batch has failed, and is
// that of the first one.
func inBatches(prs []review.PR, size int, load func([]review.PR) (map[int]string, error)) (map[int]string, error) {
	batches := slices.Collect(slices.Chunk(prs, size))
	found, errs := make([]map[int]string, len(batches)), make([]error, len(batches))
	free := make(chan struct{}, parallelBatches)
	var lookups sync.WaitGroup
	for i, batch := range batches {
		free <- struct{}{}
		lookups.Go(func() {
			defer func() { <-free }()
			found[i], errs[i] = load(batch)
		})
	}
	lookups.Wait()
	if len(batches) > 0 && !slices.Contains(errs, nil) {
		return nil, errs[0]
	}
	failures := map[int]string{}
	for i, batch := range batches {
		for _, pr := range batch {
			if errs[i] != nil {
				failures[pr.Number] = errs[i].Error()
			} else if reason, failed := found[i][pr.Number]; failed {
				failures[pr.Number] = reason
			}
		}
	}
	return failures, nil
}
