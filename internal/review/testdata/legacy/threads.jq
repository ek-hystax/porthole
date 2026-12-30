# Runs the rules of gh-pr-tools on threads.cases.json. SOURCE has the command.
include "review-state";

# Copied from thread_watch_users in common.sh, with the setting as the input.
def watchUsers:
  split(",")
  | map(gsub("^\\s+|\\s+$"; "") | sub("\\s*\\[bot\\]$"; ""; "i"))
  | map(select(length > 0) | {display: ., key: ascii_downcase})
  | reduce .[] as $u ([]; if any(.[]; .key == $u.key) then . else . + [$u] end);

# Copied from json.jq, which cannot be included.
def excerpt:
  gsub("\\s+"; " ") | gsub("^ | $"; "")
  | if length > 200 then .[0:200] | gsub(" $"; "") | . + "…" else . end;

# Copied from fetch_pr_review_state in common.sh, like the owners and the three
# kinds of buckets below.
def bucketStats($owners):
  map(threadState($owners)) as $states
  | { total: length,
      pending: ($states | map(select(. == "pending")) | length),
      answered: ($states | map(select(. == "answered")) | length),
      resolved: ($states | map(select(. == "resolved")) | length) };

map(.me as $me | .pr as $pr | .threads as $threads | (.watch | watchUsers) as $watch
  | ([$pr.author.login] + (if $me != "" and any($pr.assignees[]?; .login == $me) then [$me] else [] end)) as $owners
  | ($watch | map(.key)) as $keys
  | { name,
      threads: ($threads | map({
        state: threadState($owners),
        watched: (openerKey as $k | $keys | index($k) != null),
        excerpt: (.lastComments.nodes[0].bodyText // "" | excerpt) })),
      mine: ($threads | map(select(.comments.nodes[0].author.login == $me)) | bucketStats($owners)),
      unwatched: ($threads
        | map(. as $t | ($t | openerKey) as $k | select(($keys | index($k)) == null))
        | bucketStats($owners)),
      watched: ($watch | map(. as $u | {login: $u.display} + ($threads | map(select(openerKey == $u.key)) | bucketStats($owners)))) })
