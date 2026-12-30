#!/usr/bin/env bash
# Runs "todo" of gh-pr-tools with the arguments after the first one, on the recordings
# of todo-table and todo-table-long, and prints its table, with ␛ in place of the
# escape character and a bar at the end of each line. With STATUSES=yes the profile has an
# account for Jira, which answers with the recording of todo-table-jira. SOURCE has the
# commands.
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
lib="$1" # the lib directory of gh-pr-tools
shift
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

# The time of the test, in place of the real one: 2026-12-29T14:00:00Z.
cp -R "$lib" "$work/lib"
sed 's/(now - /(1798552800 - /' "$lib/common.jq" > "$work/lib/common.jq"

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
recording="$RECORDINGS/todo-table-jira/02-bulkfetch.json"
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
answers() { jq -c "select(.request.operation == \"$1\") | .response.body.data" "$RECORDINGS"/todo-table*/*.json; }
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
      details=$({ answers Checks; answers SizeAndMerge; } | jq -s '.[0].repository * .[1].repository')
    fi
    jq -s --arg search "$(option --search)" --argjson details "$details" '
      ($search | gsub(" +"; " ")) as $search
      | [.[] | select(.request.operation == "SearchPRs" and (.request.variables.search | startswith($search + " ")))]
      | if length == 1 then .[0] else error("no recording of the search \($search)") end
      | .response.body.data.search.nodes
      | map(
          (.author // {login: ""}) as $author
          | $details["pr\(.number)"] as $more
          | del(.reviewRequests, .reviews) + {
              author: {login: ((if ($author.__typename // "") == "User" then "" else "app/" end) + $author.login)},
              reviewRequests: [.reviewRequests.nodes[].requestedReviewer | if .combinedSlug then {slug: .combinedSlug} else . end],
              reviews: .reviews.nodes
            }
          + if $more == null then {} else
              ($more | {changedFiles, additions, deletions, mergeable, mergeStateStatus}) + {
                statusCheckRollup: [$more.rollupCommits.nodes[0].commit.statusCheckRollup.contexts.nodes[]?
                  | if .__typename == "CheckRun"
                    then {name, status, conclusion: (.conclusion // ""), startedAt, workflowName: .checkSuite.workflowRun.workflow.name}
                    else {context, state, startedAt: .createdAt} end]
              } end)' "$RECORDINGS"/todo-table/*.json ;;
  "api graphql --input -")
    query=$(jq -r .query)
    operation=ReviewThreads
    if [[ "$query" != *"changedFiles"* ]]; then operation=MoreReviewThreads; fi
    # Both tools have to ask for the same pages.
    pages() { grep -oE '\w+: ?pullRequest\(number: ?[0-9]+' | tr -d ' ' | sort; }
    recorded=$(jq -r "select(.request.operation == \"$operation\") | .request.query[]" "$RECORDINGS"/todo-table/*.json | pages)
    [ "$(pages <<<"$query")" = "$recorded" ] || fail "other pages than in the recording of $operation"
    answers "$operation" | jq '{data: .}' ;;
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

RECORDINGS="$here/../recordings" PATH="$work/bin:$PATH" XDG_CONFIG_HOME="$work/config" GH_PR_TOOLS_PROFILE=backend \
  bash "$work/lib/todo.sh" --include-drafts "$@" | sed $'s/\x1b/␛/g; s/$/|/'
