# Runs the rules of gh-pr-tools on approval.cases.json. SOURCE has the command.
include "common";

# Copied from todo.jq, which cannot be included, with $me as an argument.
def mineState($me):
  reviewBy($me) as $m
  | if $m == null then "-"
    else $m.state | ascii_downcase | gsub("_"; " ")
    end;

def needsRereview($me):
  reviewBy($me) as $m
  | ($m.submittedAt // null) != null
    and ((.updatedAt | fromdateiso8601) > ($m.submittedAt | fromdateiso8601));

def waitingSince($me):
  reviewBy($me) as $m
  | if ($m == null or $m.submittedAt == null) then .createdAt
    elif needsRereview($me) then .updatedAt
    else $m.submittedAt
    end;

def needsMyAction($me):
  reviewBy($me) as $m
  | ($m == null or $m.state != "APPROVED" or needsRereview($me));

# teams has the members of the teams of the organization, by slug. todo.sh asks
# GitHub which of them the user is on. Here they are the ones that have $me.
map(.name as $name | .me as $me | .threshold as $threshold | (.teams // {}) as $teamMembers
  | ([$teamMembers[] | select(index($me) != null)[]] | unique) as $teamLogins
  | .pr
  | .author.login as $author
  | { name: $name,
      approvers: approverLogins($author),
      staleApprovers: staleApproverLogins($author),
      changesRequestedBy: changesRequestedLogins($author),
      verdict: approvalVerdict(approvalStats($author; []); $threshold),
      teamApprovers: teamApproverLogins($author; $teamLogins),
      staleTeamApprovers: staleTeamApproverLogins($author; $teamLogins),
      isReviewer: isReviewer($me; $teamMembers),
      requested: requestedFrom($me; $teamMembers),
      waitingSince: waitingSince($me),
      mine: mineState($me),
      newChanges: needsRereview($me),
      needsAction: needsMyAction($me) })
