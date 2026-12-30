#!/usr/bin/env bash
# Runs fetch_prs_by_number of gh-pr-tools on checks.cases.json and prints what its
# rules say about the checks of each PR, and what it asked GitHub for. SOURCE has
# the command.
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
dir="$1" # the lib directory of gh-pr-tools, which common.sh reads too
source "$dir/common.sh"
REPO=yourorg/backend
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

# In place of the real gh. It stores the request and gives the answer.
gh() {
  printf '%s\n' "$@" > "$work/request"
  jq -c .answer "$work/case"
}

jq -c '.[]' "$here/checks.cases.json" | while IFS= read -r case; do
  printf '%s' "$case" > "$work/case"
  prs=$(fetch_prs_by_number "$(jq -r '.prs[]' <<<"$case")")
  # The request becomes its list of PRs, such as "pr101: 101 commits last 1 contexts first 100".
  requested=$(jq -Rs '
    [match("(\\w+):pullRequest\\(number:(\\d+)\\)|(commits|contexts)\\((first|last):(\\d+)\\)"; "g") | [.captures[].string]]
    | reduce .[] as $m ([];
        if $m[0] then . + ["\($m[0]): \($m[1])"] else .[-1] += " \($m[2]) \($m[3]) \($m[4])" end)' "$work/request")
  # ciOut and what it needs are copied from json.jq, which cannot be included.
  jq -L "$dir" --argjson case "$case" --argjson requested "$requested" '
    include "common";
    def uniqKeepOrder:
      reduce .[] as $n ([]; if any(.[]; . == $n) then . else . + [$n] end);
    def checkName:
      if (.workflowName // "") != "" and .name then "\(.workflowName) / \(.name)" else (.name // .context // "") end;
    def ciOut:
      { state: (ciState | if . == "-" then "none" else . end),
        failedJobs: ([ latestChecks[] | select(ciFail(.)) | checkName | select(. != "") ] | uniqKeepOrder | .[0:20]) };
    { name: $case.name, request: $requested, prs: map({number} + ciOut) }' <<<"$prs"
done | jq -s .
