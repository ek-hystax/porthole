package review

import "slices"

// Teams are the teams that the user is on. No teams and nil are not the same: nil
// means that they are not known.
type Teams struct {
	List []Team
	// More says that the user is on more teams than are in List.
	More bool
}

// Team is one team that the user is on.
type Team struct {
	Name string // with the organization, such as "yourorg/backend"
	// Above are the names of the teams that this one is nested in. Its members count
	// as members of those too.
	Above   []string
	Members []string // logins, also those of the teams nested in this one
	// MoreMembers says that the team has more members than are in Members.
	MoreMembers bool
}

// has says whether a request to the team with this name is one to the user. It is
// false when the teams are nil.
func (t *Teams) has(name string) bool {
	return t != nil && slices.ContainsFunc(t.List, func(team Team) bool {
		return team.Name == name || slices.Contains(team.Above, name)
	})
}

// hasMember says whether this person is on one of the teams.
func (t *Teams) hasMember(login string) bool {
	return slices.ContainsFunc(t.List, func(team Team) bool { return slices.Contains(team.Members, login) })
}

// TeamApproval is the part of the approvals that comes from the teams of the user.
// The lists have the order of those in Approval.
type TeamApproval struct {
	Approvers      []string
	StaleApprovers []string
}

// ByTeams returns the approvals from people on one of these teams, and the user is
// one of them. It is nil when the teams are not known. When Teams.More or a
// Team.MoreMembers is set, someone may be missing.
func (a Approval) ByTeams(teams *Teams) *TeamApproval {
	if teams == nil {
		return nil
	}
	onATeam := func(logins []string) []string {
		var members []string
		for _, login := range logins {
			if teams.hasMember(login) {
				members = append(members, login)
			}
		}
		return members
	}
	return &TeamApproval{Approvers: onATeam(a.Approvers), StaleApprovers: onATeam(a.StaleApprovers)}
}
