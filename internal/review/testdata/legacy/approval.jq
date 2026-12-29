# Runs the rules of gh-pr-tools on approval.cases.json. SOURCE has the command.
include "common";

# Copied from todo.jq, which cannot be included, with $me as an argument.
def waitingSince($me):
  reviewBy($me) as $m
  | if ($m == null or $m.submittedAt == null) then .createdAt
    elif (.updatedAt | fromdateiso8601) > ($m.submittedAt | fromdateiso8601) then .updatedAt
    else $m.submittedAt
    end;

map(.name as $name | .me as $me | .threshold as $threshold | .pr
  | .author.login as $author
  | { name: $name,
      approvers: approverLogins($author),
      staleApprovers: staleApproverLogins($author),
      changesRequestedBy: changesRequestedLogins($author),
      verdict: approvalVerdict(approvalStats($author; []); $threshold),
      isReviewer: isReviewer($me; {}),
      requested: requestedFrom($me; {}),
      waitingSince: waitingSince($me) })
