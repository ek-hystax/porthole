# What the rules of gh-pr-tools say about the ticket of each case. SOURCE has the
# command. "branch" is the rule of todo and mine, and "branchOrTitle" that of track
# and prd. The pattern is made as in todo.sh.
include "common";

map(
  (((if .prefix == "" then "[A-Za-z]+" else .prefix end)) + "-[0-9]+") as $pattern
  | {
      name,
      branch: jiraKeyFromBranch($pattern),
      branchOrTitle: jiraKeyFromBranchOrTitle($pattern)
    }
)
