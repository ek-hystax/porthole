package teamcache

import (
	"strings"
	"time"

	"github.com/ek-hystax/porthole/internal/review"
)

// Members returns the members of any team, as PutMembers has stored them for the same
// viewer. known is false when the cache does not have them or has them for too long. team
// has the organization in it, such as "yourorg/web".
func (c Cache) Members(viewer, team string) (logins []string, known bool) {
	org, name := membersEntry(viewer, team)
	teams, _ := c.Get(org, name)
	if teams == nil || len(teams.List) != 1 {
		return nil, false
	}
	return teams.List[0].Members, true
}

// PutMembers stores every member of a team, as GitHub has shown them to this viewer at a
// time. Another account may not be allowed to see the team.
func (c Cache) PutMembers(viewer, team string, logins []string, at time.Time) error {
	org, name := membersEntry(viewer, team)
	return c.Put(org, name, &review.Teams{List: []review.Team{{Name: team, Members: logins}}}, at)
}

// membersEntry names the entry of one team. No login has a slash in it, so it is never that of
// the teams that an account is on.
func membersEntry(viewer, team string) (org, name string) {
	org, slug, _ := strings.Cut(team, "/")
	return org, viewer + "/" + slug
}
