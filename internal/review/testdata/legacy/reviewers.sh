#!/usr/bin/env bash
# Runs prd.jq of gh-pr-tools on approval.cases.json and reviewers.cases.json, and prints
# who it lists under "Approved by:" and "Waiting on:". Each is a line of its text, without
# colours, "(team)" and the place of the Telegram link. LIB is the lib directory of a
# checkout of gh-pr-tools, at the commit that SOURCE names:
#
#     bash reviewers.sh "$LIB" > reviewers.want.json
set -euo pipefail
lib="$1"
cd "$(dirname "${BASH_SOURCE[0]}")"
jq -c '.[]' approval.cases.json reviewers.cases.json | while read -r case; do
  jq .pr <<<"$case" | jq -r -L "$lib" \
    --argjson jiraStatuses '{}' --argjson teamLogins '[]' --argjson approvalThreshold 1 --argjson tgmap '{}' \
    --arg jiraBase '' --arg jiraPattern '[A-Z]+-[0-9]+' \
    --argjson teamMembers "$(jq '.teams // {}' <<<"$case")" -f "$lib/prd.jq" \
    | jq -Rn --argjson name "$(jq .name <<<"$case")" '
      [inputs | gsub("\u001b\\[[0-9;]*m"; "")] as $lines
      | def list($title): ($lines | index($title)) as $start
          | if $start == null then [] else
              $lines[$start + 1:] | .[:(index("") // length)]
              | map(sub(" +-$"; "") | gsub(" +"; " ") | sub("^ "; ""))
            end;
      {$name, approved: list("Approved by:"), waiting: list("Waiting on:")}'
done | jq -s .
