package cli

import (
	"context"
	"fmt"
	"runtime"
	"slices"
	"sync"

	"github.com/spf13/cobra"

	"github.com/ek-hystax/porthole/internal/config"
	"github.com/ek-hystax/porthole/internal/github"
	"github.com/ek-hystax/porthole/internal/review"
	"github.com/ek-hystax/porthole/internal/teamcache"
)

// teamLookup is the result of looking up the teams of the user.
type teamLookup struct {
	teams    *review.Teams // nil when the lookup failed
	err      error         // why it failed
	cacheErr error         // why the cache cannot be used
}

// loadTeams returns the teams that the user is on in the organization of the
// profile. A team with many members may lack some of them. The teams come from the
// cache when it has them. Without them the rest is still of use, so the error only
// means that ctx is done.
func (a *App) loadTeams(ctx context.Context, client *github.Client, s config.Settings, viewer string) (teamLookup, error) {
	var lookup teamLookup
	cache := teamcache.Cache{Lifetime: s.TeamCache, Now: a.Now}
	if s.TeamCache > 0 {
		cache.Dir, lookup.cacheErr = teamcache.Dir(runtime.GOOS, a.Getenv)
	}
	if cache.Dir != "" {
		if lookup.teams = cache.Get(s.Org, viewer); lookup.teams != nil {
			return lookup, nil
		}
	}
	lookup.teams, lookup.err = client.Teams(ctx, s.Org, viewer)
	if err := ctx.Err(); err != nil {
		return teamLookup{}, fmt.Errorf("look up your teams: %w", err)
	}
	if cache.Dir != "" && lookup.err == nil {
		lookup.cacheErr = cache.Put(s.Org, viewer, lookup.teams)
	}
	return lookup, nil
}

// warnAboutTeams says what is not known about the teams of the user.
func (a *App) warnAboutTeams(cmd *cobra.Command, lookup teamLookup) {
	if lookup.err != nil {
		a.warn(cmd, "your teams are not known, so a PR that asks only a team of yours may be missing, or be listed as not requested from you: %v", lookup.err)
	}
	if lookup.teams != nil && lookup.teams.More {
		a.warn(cmd, "you are on more than 100 teams, and only the first 100 are looked at. A PR that asks another one may be missing, or be listed as not requested from you")
	}
	if lookup.cacheErr != nil {
		a.warn(cmd, "your teams are not cached, so every run asks GitHub for them: %v. To turn the cache off, set team_cache to 0", lookup.cacheErr)
	}
}

// parallelSearches is how many searches run at the same time. GitHub refuses
// bursts of them.
const parallelSearches = 4

// searchForTeams runs one search for each team, and returns the PRs that ask one of
// them, with the names of the teams that are asked by more PRs than the limit. A PR
// can be in the result several times.
func searchForTeams(teams *review.Teams, search func(qualifier string) (github.FoundPRs, error)) (prs []review.PR, more []string, err error) {
	if teams == nil {
		return nil, nil, nil
	}
	for batch := range slices.Chunk(teams.List, parallelSearches) {
		found, errs := make([]github.FoundPRs, len(batch)), make([]error, len(batch))
		var searches sync.WaitGroup
		for i, team := range batch {
			searches.Go(func() { found[i], errs[i] = search("team-review-requested:" + team.Name) })
		}
		searches.Wait()
		for i, team := range batch {
			if errs[i] != nil {
				return nil, nil, fmt.Errorf("find the PRs that ask the team %s: %w", team.Name, errs[i])
			}
			prs = append(prs, found[i].PRs...)
			if found[i].More {
				more = append(more, team.Name)
			}
		}
	}
	return prs, more, nil
}
