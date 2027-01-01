package cli

import (
	"context"
	"fmt"
	"maps"
	"runtime"
	"slices"
	"strings"
	"time"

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
	// missingMembers says why some members of a team are not known, by its name, and
	// membersCacheErr why those that were looked up cannot be stored in the cache.
	missingMembers  map[string]string
	membersCacheErr error
}

// teamEntry is where the teams of one account in one organization are cached.
type teamEntry struct {
	cache      teamcache.Cache // without a Dir when there is none
	org, login string
	at         time.Time // when the teams were looked up, by this run or an earlier one
}

func (e teamEntry) store(teams *review.Teams) error {
	if e.cache.Dir == "" {
		return nil
	}
	return e.cache.Put(e.org, e.login, teams, e.at)
}

// loadTeams returns the teams that the user is on in the organization of the
// profile, and where they are cached. A team with many members may lack some of them.
// The teams come from the cache when it has them. Without them the rest is still of
// use, so the error only means that ctx is done.
func (a *App) loadTeams(ctx context.Context, client *github.Client, s config.Settings, viewer string) (teamLookup, teamEntry, error) {
	var lookup teamLookup
	entry := teamEntry{cache: teamcache.Cache{Lifetime: s.TeamCache, Now: a.Now}, org: s.Org, login: viewer}
	if s.TeamCache > 0 {
		entry.cache.Dir, lookup.cacheErr = teamcache.Dir(runtime.GOOS, a.Getenv)
	}
	if entry.cache.Dir != "" {
		if lookup.teams, entry.at = entry.cache.Get(s.Org, viewer); lookup.teams != nil {
			return lookup, entry, nil
		}
	}
	entry.at = a.Now()
	lookup.teams, lookup.err = client.Teams(ctx, s.Org, viewer)
	if err := ctx.Err(); err != nil {
		return teamLookup{}, teamEntry{}, fmt.Errorf("look up your teams: %w", err)
	}
	if lookup.err == nil && lookup.cacheErr == nil {
		lookup.cacheErr = entry.store(lookup.teams)
	}
	return lookup, entry, nil
}

// completeTeams looks up the members that the teams lack, when one of them can be an
// approver of these PRs. Teams from the cache can lack some too. It returns the PRs
// that may still have more approvals from the teams than are known. The error only
// means that ctx is done.
func completeTeams(ctx context.Context, client *github.Client, prs []review.PR, lookup *teamLookup, entry teamEntry) ([]string, error) {
	unsure := func() []string {
		return prsWhere(prs, func(pr review.PR) bool {
			// How many approvals are needed does not matter here.
			byTeams := pr.Approval(1).ByTeams(lookup.teams)
			return byTeams == nil || byTeams.More
		})
	}
	names := unsure()
	if len(names) == 0 || lookup.teams == nil || !lookup.teams.LackMembers() {
		return names, nil
	}
	lookup.missingMembers = client.LoadMembers(ctx, lookup.teams)
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("look up the members of your teams: %w", err)
	}
	if lookup.cacheErr == nil { // or the user is told already
		lookup.membersCacheErr = entry.store(lookup.teams)
	}
	return unsure(), nil
}

// warnAboutTeams says what is not known about the teams of the user, for a command that
// searches for the PRs that ask them.
func (a *App) warnAboutTeams(cmd *cobra.Command, lookup teamLookup) {
	if lookup.err != nil {
		a.warn(cmd, "your teams are not known, so a PR that asks only a team of yours may be missing, or be listed as not requested from you: %v", lookup.err)
	}
	if lookup.teams != nil && lookup.teams.More {
		a.warn(cmd, "you are on more than 100 teams, and only the first 100 are looked at. A PR that asks another one may be missing, or be listed as not requested from you")
	}
	a.warnAboutTeamCache(cmd, lookup)
}

func (a *App) warnAboutTeamCache(cmd *cobra.Command, lookup teamLookup) {
	if lookup.cacheErr != nil {
		a.warn(cmd, "your teams are not cached, so every run asks GitHub for them: %v. To turn the cache off, set team_cache to 0", lookup.cacheErr)
	}
}

// warnAboutTeamApprovals says when the table may show too few approvals from the teams
// of the user, or cannot show how many there are.
func (a *App) warnAboutTeamApprovals(cmd *cobra.Command, lookup teamLookup, unsure []string) {
	if lookup.membersCacheErr != nil {
		a.warn(cmd, "the members of your large teams are not cached, so every run asks GitHub for them: %v. To turn the cache off, set team_cache to 0", lookup.membersCacheErr)
	}
	if len(unsure) == 0 {
		return
	}
	if lookup.teams == nil {
		a.warn(cmd, "how many approvals are from your teams is not known, and the table has a %s for it", notKnown)
		return
	}
	var reasons []string
	for _, team := range slices.Sorted(maps.Keys(lookup.missingMembers)) {
		reasons = append(reasons, fmt.Sprintf("not every member of %s is known (%s)", team, lookup.missingMembers[team]))
	}
	if lookup.teams.More {
		reasons = append(reasons, "only the first 100 of your teams are looked at")
	}
	a.warn(cmd, "%s may have more approvals from your teams than the table says: %s", strings.Join(unsure, ", "), strings.Join(reasons, "; "))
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
		var qualifiers []string
		for _, team := range batch {
			qualifiers = append(qualifiers, "team-review-requested:"+team.Name)
		}
		found, errs := searchAtOnce(qualifiers, search)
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
