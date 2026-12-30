#!/usr/bin/env bash
# Runs fetch_pr_review_state of gh-pr-tools on threads.cases.json and prints what
# it returns and what it asked GitHub for. SOURCE has the command.
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
dir="$1" # the lib directory of gh-pr-tools, which common.sh reads too
source "$dir/common.sh"
REPO=yourorg/backend
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

# In place of the real gh. It stores each request and gives the answers in turn.
gh() {
  local n
  n=$(find "$work" -name 'request-*' | wc -l | tr -d ' ')
  cat > "$work/$(printf 'request-%02d' "$n")"
  jq -ce --argjson n "$n" '.answers[$n]' "$work/case"
}

jq -c '.[]' "$here/threads.cases.json" | while IFS= read -r case; do
  rm -f "$work"/request-*
  printf '%s' "$case" > "$work/case"
  THREAD_WATCH_USERS=$(jq -r .watch <<<"$case")
  want=$(jq -r 'if .files then "all" else "threads" end' <<<"$case")
  state=$(fetch_pr_review_state "$(jq -c .prs <<<"$case")" me "$want" "$(thread_watch_users)")
  # Each request becomes its list of pages, such as "t1: 1 reviewThreads 100 after abc".
  cat "$work"/request-* | jq -s --argjson case "$case" --argjson state "$state" '
    { name: $case.name, state: $state,
      requests: map(.variables as $v
        | [.query | match("(\\w+):pullRequest\\(number:(\\d+)\\)|(reviewThreads|files)\\(first:(\\d+)(?:,after:\\$(\\w+))?\\)"; "g") | [.captures[].string]]
        | reduce .[] as $m ([];
            if $m[0] then . + ["\($m[0]): \($m[1])"]
            else .[-1] += " \($m[2]) \($m[3])" + (if $m[4] then " after \($v[$m[4]])" else "" end) end)) }'
done | jq -s .
