#!/usr/bin/env bash
# Sets up gh-pr-tools for todo.sh, mine.sh, track.sh, prd.sh and stale-branches.sh, which
# source this file. They set $lib, the lib directory of gh-pr-tools, and $sets, the names of
# the recordings to answer with. The function gh_pr_tools then runs a command. With
# STATUSES=yes the profile has an account for Jira.
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

# The time of the test, in place of the real one: 2026-12-29T14:00:00Z.
cp -R "$lib" "$work/lib"
sed 's/(now - /(1798552800 - /' "$lib/common.jq" > "$work/lib/common.jq"
sed 's/(now | floor/(1798552800 | floor/' "$lib/json.jq" > "$work/lib/json.jq"

mkdir -p "$work/config/gh-pr-tools/profiles" "$work/bin"
cat > "$work/config/gh-pr-tools/profiles/backend.sh" <<'PROFILE'
REPO=yourorg/backend
ORG=yourorg
GH_USERNAME=your-login
JIRA_PREFIX=PROJ
JIRA_SITE=https://yourorg.atlassian.net
APPROVAL_THRESHOLD=2
THREAD_WATCH_USERS=some-bot,A-Lead[bot]
PROFILE
if [ "${STATUSES:-}" = yes ]; then
  cat >> "$work/config/gh-pr-tools/profiles/backend.sh" <<'PROFILE'
JIRA_EMAIL=you@example.com
JIRA_CLOUD_ID=00000000-0000-4000-8000-000000000001
JIRA_API_TOKEN=fake-jira-token
PROFILE
fi

cat > "$work/bin/curl" <<'CURL'
#!/usr/bin/env bash
# In place of the real curl. It gives the recorded statuses for the recorded request.
set -euo pipefail
recording=$(grep -l /issue/bulkfetch $RECORDINGS)
[[ "$*" == "-sS -o $3 -w %{http_code} --max-time 20 -u you@example.com:fake-jira-token -X POST $(jq -r .request.url "$recording") "* ]]
jq -e --slurpfile recorded "$recording" '. == $recorded[0].request.body' > /dev/null
jq .response.body "$recording" > "$3"
printf 200
CURL
chmod +x "$work/bin/curl"

cat > "$work/bin/gh" <<'GH'
#!/usr/bin/env bash
# In place of the real gh. It finds the recorded answer to a request, and gives it the
# form that gh gives to it.
set -euo pipefail
fail() { echo "fake gh: $1" >&2; exit 1; }
answers() { jq -c "select(.request.operation == \"$1\") | .response.body.data" $RECORDINGS; }
arguments="$*"
option() { # the value after an option
  local next=false argument
  for argument in "${all[@]}"; do
    if [ "$next" = true ]; then printf '%s' "$argument"; return; fi
    if [ "$argument" = "$1" ]; then next=true; fi
  done
}
all=("$@")
case "$arguments" in
  "pr list "*)
    details='{}'
    if [[ "$arguments" == *statusCheckRollup* ]]; then
      details=$({ answers Checks; answers SizeAndMerge; } | jq -s 'map(.repository) | reduce .[] as $part ({}; . * $part)')
    fi
    jq -s --arg search "$(option --search)" --arg fields "$(option --json)" --argjson details "$details" '
      ($search | gsub(" +"; " ")) as $search
      | [.[] | if $search == "is:open sort:created-asc"
          then select(.request.operation == "OpenPRs") | .response.body.data.repository.pullRequests.nodes
          else select(.request.operation == "SearchPRs" and (.request.variables.search | startswith($search + " ")))
            | .response.body.data.search.nodes end]
      | if length == 1 then .[0] else error("no recording of the search \($search)") end
      | map(
          (.author // {login: ""}) as $author
          | $details["pr\(.number)"] as $more
          | del(.reviewRequests, .reviews) + {
              author: {login: ((if ($author.__typename // "") == "User" then "" else "app/" end) + $author.login)},
              reviewRequests: [.reviewRequests.nodes[].requestedReviewer
                | if .combinedSlug then {slug: .combinedSlug, name} elif .login then . else empty end],
              reviews: [.reviews.nodes[] | .author //= {login: ""}],
              assignees: (.assignees.nodes // [])
            }
          + if $more == null then {} else
              ($more | {changedFiles, additions, deletions, mergeable, mergeStateStatus}) + {
                statusCheckRollup: [$more.rollupCommits.nodes[0].commit.statusCheckRollup.contexts.nodes[]?
                  | if .__typename == "CheckRun"
                    then {name, status, conclusion: (.conclusion // ""), startedAt: (.startedAt // "0001-01-01T00:00:00Z"), workflowName: .checkSuite.workflowRun.workflow.name}
                    else {context, state, startedAt: .createdAt} end]
              } end
          | with_entries(select(.key | IN($fields | split(",")[]))))' $RECORDINGS ;;
  "api graphql --input -")
    query=$(jq -r .query)
    if [[ "$query" == *":search("* ]]; then
      # Both tools have to search for the same tickets, in the same order.
      recorded=$(jq -r 'select(.request.operation == "PRsOfTickets") | .request.variables | to_entries[] | select(.key | startswith("search")) | "\(.key) \(.value)"' $RECORDINGS | sort | cut -d' ' -f2-)
      [ "$(grep -oE 'repo:[^"]+' <<<"$query")" = "$recorded" ] || fail "other searches than in the recording"
      answers PRsOfTickets | jq '{data: .}'
      exit
    fi
    operation=ReviewThreads
    if [[ "$query" == *"after:"* ]]; then operation=MoreReviewThreads; fi
    # Both tools have to ask for the same pages.
    pages() { grep -oE '\w+: ?pullRequest\(number: ?[0-9]+' | tr -d ' ' | sort; }
    recorded=$(jq -r "select(.request.operation == \"$operation\") | .request.query[]" $RECORDINGS | pages)
    [ "$(pages <<<"$query")" = "$recorded" ] || fail "other pages than in the recording of $operation"
    answers "$operation" | jq '{data: .}' ;;
  "api graphql "*rollupCommits:*)
    numbers() { grep -oE 'pullRequest\(number: ?[0-9]+' | tr -d ' ' | sort; }
    recorded=$(jq -r 'select(.request.operation == "PRsByNumber") | .request.query[]' $RECORDINGS | numbers)
    [ "$(numbers <<<"$arguments")" = "$recorded" ] || fail "other PRs than in the recording of PRsByNumber"
    { answers PRsByNumber; answers Checks; answers SizeAndMerge; } | jq -s '{data: (reduce .[] as $part ({}; . * $part))}' ;;
  "api graphql "*userLogins*)
    answers Teams | jq '{data: {organization: {teams: {nodes: [.repositoryOwner.teams.nodes[] | .slug = (.combinedSlug | split("/")[1])]}}}}' ;;
  "api graphql "*"team(slug:"*)
    # The teams of others have no recording. GitHub would list their members, and the
    # user is not one of them.
    answers Teams | jq --arg query "$arguments" '
      [.repositoryOwner.teams.nodes[] | .slug = (.combinedSlug | split("/")[1])] as $teams
      | [$query | match("(t\\d+):team\\(slug:\"([^\"]+)\"\\)"; "g") | {key: .captures[0].string, value: .captures[1].string}]
      | {data: {organization: (map(.value as $slug | .value = ($teams | map(select(.slug == $slug)) | first)) | from_entries)}}' ;;
  "api orgs/yourorg/teams/server-team/members "*)
    answers TeamMembers | jq '.organization.team.members.nodes' ;;
  *) fail "unexpected arguments: $arguments" ;;
esac
GH
chmod +x "$work/bin/gh"

RECORDINGS=$(for set in $sets; do ls "$here/../recordings/$set"/*.json; done)
export RECORDINGS

gh_pr_tools() {
  local command="$1"
  shift
  PATH="$work/bin:$PATH" XDG_CONFIG_HOME="$work/config" GH_PR_TOOLS_PROFILE=backend bash "$work/lib/$command.sh" "$@"
}

# readable writes ␛ in place of the escape character and a bar at the end of each line.
readable() { sed $'s/\x1b/␛/g; s/$/|/'; }
