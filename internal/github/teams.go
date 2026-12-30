package github

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/ek-hystax/porthole/internal/review"
)

// The first request has the teams with up to 100 members each, as in gh-pr-tools.
// An account that is a person and no organization has no teams, and that is no
// error.
//
// GitHub does not say whether userLogins finds a team when the user is only on one
// nested in it. The ancestors make sure that a request to such a team counts.
const teamsQuery = `query Teams($org: String!, $login: String!) {
  repositoryOwner(login: $org) {
    __typename
    ... on Organization {
      teams(first: 100, userLogins: [$login]) {
        pageInfo { hasNextPage }
        nodes {
          combinedSlug
          ancestors(first: 100) { nodes { combinedSlug } }
          members(first: 100) { pageInfo { hasNextPage endCursor } nodes { login } }
        }
      }
    }
  }
}`

const teamMembersQuery = `query TeamMembers($org: String!, $team: String!, $after: String) {
  organization(login: $org) {
    team(slug: $team) {
      members(first: 100, after: $after) { pageInfo { hasNextPage endCursor } nodes { login } }
    }
  }
}`

type teamNode struct {
	CombinedSlug string `json:"combinedSlug"`
	Ancestors    struct {
		Nodes []struct {
			CombinedSlug string `json:"combinedSlug"`
		} `json:"nodes"`
	} `json:"ancestors"`
	Members connection[*actor] `json:"members"`
}

// Teams looks up the teams of an organization that a person is on, with up to 100
// members of each. LoadMembers gets the rest. Only the first 100 teams are looked at.
//
// The result is nil when the error is not.
func (c *Client) Teams(ctx context.Context, org, login string) (*review.Teams, error) {
	var data struct {
		RepositoryOwner *struct {
			Typename string                `json:"__typename"`
			Teams    connection[*teamNode] `json:"teams"`
		} `json:"repositoryOwner"`
	}
	partial, err := c.GraphQL(ctx, teamsQuery, map[string]any{"org": org, "login": login}, &data)
	owner := data.RepositoryOwner
	switch {
	case err != nil:
		return nil, err
	case owner == nil && len(partial) == 0:
		return nil, fmt.Errorf("GitHub has no organization or user %s", org)
	case len(partial) > 0:
		return nil, fmt.Errorf("GitHub did not return every team: %w", partial)
	case owner.Typename != "Organization":
		return &review.Teams{}, nil
	case owner.Teams.Nodes == nil || slices.ContainsFunc(owner.Teams.Nodes, incompleteTeam):
		return nil, fmt.Errorf("GitHub did not return every team: %w", partial) // which gives no reason
	}
	teams := &review.Teams{More: owner.Teams.PageInfo.HasNextPage}
	for _, node := range owner.Teams.Nodes {
		team := review.Team{Name: node.CombinedSlug, Members: logins(node.Members), MoreMembers: node.Members.PageInfo.HasNextPage}
		for _, above := range node.Ancestors.Nodes {
			team.Above = append(team.Above, above.CombinedSlug)
		}
		teams.List = append(teams.List, team)
	}
	return teams, nil
}

// LoadMembers completes the teams that have more members than are listed. Only the
// split of the approvals needs them. A list of PRs does not, and it must not fail or
// wait because of a page of members.
//
// The result has the name of each team that stays as it was, with the reason.
func (c *Client) LoadMembers(ctx context.Context, teams *review.Teams) map[string]string {
	failures := map[string]string{}
	for i := range teams.List {
		team := &teams.List[i]
		if !team.MoreMembers {
			continue
		}
		members, err := c.members(ctx, team.Name)
		if err != nil {
			failures[team.Name] = err.Error()
			continue
		}
		team.Members, team.MoreMembers = members, false
	}
	return failures
}

func incompleteTeam(t *teamNode) bool {
	return t == nil || t.CombinedSlug == "" || t.Ancestors.Nodes == nil || incompleteMembers(t.Members)
}

func incompleteMembers(members connection[*actor]) bool {
	return members.Nodes == nil || slices.Contains(members.Nodes, nil)
}

func logins(members connection[*actor]) []string {
	var list []string
	for _, member := range members.Nodes {
		list = append(list, member.Login)
	}
	return list
}

// members returns every member of a team. name has the organization in it. It starts
// at the first page, because the known members can come from the cache, and the place
// where they end can have moved since.
func (c *Client) members(ctx context.Context, name string) ([]string, error) {
	org, slug, _ := strings.Cut(name, "/")
	variables := map[string]any{"org": org, "team": slug, "after": nil}
	var list []string
	for { // GitHub ends this with the last page, and a done ctx does with an error
		var data struct {
			Organization struct {
				Team struct {
					Members connection[*actor] `json:"members"`
				} `json:"team"`
			} `json:"organization"`
		}
		partial, err := c.GraphQL(ctx, teamMembersQuery, variables, &data)
		if err != nil {
			return nil, err
		}
		page := data.Organization.Team.Members
		if len(partial) > 0 || incompleteMembers(page) {
			return nil, fmt.Errorf("GitHub did not return every member: %w", partial)
		}
		list = append(list, logins(page)...)
		if !page.PageInfo.HasNextPage {
			return list, nil
		}
		variables["after"] = page.PageInfo.EndCursor
	}
}
