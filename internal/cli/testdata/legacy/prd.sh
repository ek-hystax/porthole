#!/usr/bin/env bash
# Runs "prd" of gh-pr-tools with the arguments after the first one, and prints its text with
# ␛ in place of the escape character and a bar at the end of each line. The first argument is
# the lib directory of gh-pr-tools, at the commit that SOURCE names. SETS names the recordings
# that it runs on. With STATUSES=yes the profile has an account for Jira.
#
# To make the stored files again, run this here:
#
#     STATUSES=yes SETS="prd mine-teams prd-jira" bash prd.sh "$LIB" 501 > prd.txt
#     SETS="prd-approved mine-teams" bash prd.sh "$LIB" 502 > prd-approved.txt
#     SETS="prd-stale mine-teams" bash prd.sh "$LIB" 503 > prd-stale.txt
#     SETS="prd-nobody" bash prd.sh "$LIB" 504 > prd-nobody.txt
#
# "SETS='prd-ticket prd mine-teams' bash prd.sh "$LIB" PROJ-51" and "SETS='prd-branch prd
# mine-teams' bash prd.sh "$LIB" exports" print what 501 does, without the status.
set -euo pipefail
lib="$1"
shift
sets="$SETS"
source "$(dirname "${BASH_SOURCE[0]}")/tools.sh"
echo '{"bob": "bob_tg", "cid": "cid_tg", "fay": "fay_tg"}' > "$work/config/gh-pr-tools/tg-map.json"

# tools.sh has the fake gh for the lists of PRs. This one is for what only "prd" asks.
mv "$work/bin/gh" "$work/gh-for-lists"
export GH_FOR_LISTS="$work/gh-for-lists"
cat > "$work/bin/gh" <<'GH'
#!/usr/bin/env bash
set -euo pipefail
case "$*" in
  "pr view "*)
    jq -es --arg number "$3" --arg fields "$7" '
      def login: {login: ((if (.__typename // "User") == "User" then "" else "app/" end) + .login)};
      [.[] | select(.request.operation == "PR" and (.request.variables.number | tostring) == $number)]
      | if length == 1 then .[0] else error("no recording of #\($number)") end
      | .response.body.data.repository.pullRequest
      | .author |= login
      | .reviewRequests = [.reviewRequests.nodes[].requestedReviewer
          | if .combinedSlug then {slug: .combinedSlug} elif .login then . else empty end]
      | .reviews = [.reviews.nodes[] | .author //= {login: ""}]
      | with_entries(select(.key | IN($fields | split(",")[])))' $RECORDINGS ;;
  "pr list "*" --head "*)
    jq -es --arg branch "$6" '
      [.[] | select(.request.operation == "PRsOfBranch" and .request.variables.branch == $branch)]
      | if length == 1 then .[0] else error("no recording of the branch \($branch)") end
      | .response.body.data.repository.pullRequests.nodes' $RECORDINGS ;;
  "api graphql "*"team(slug:"*)
    jq -es --arg query "$*" '
      [.[] | select(.request.operation == "TeamMembers")] as $recorded
      | [$query | match("(t\\d+):team\\(slug:\"([^\"]+)\"\\)"; "g") | {key: .captures[0].string, value: .captures[1].string}]
      | map(.value as $slug | .value = ($recorded | map(select(.request.variables.team == $slug)) | first
          | .response.body.data.organization.team + {slug: $slug}))
      | {data: {organization: from_entries}}' $RECORDINGS ;;
  *) exec "$GH_FOR_LISTS" "$@" ;;
esac
GH
chmod +x "$work/bin/gh"
gh_pr_tools prd "$@" | readable
