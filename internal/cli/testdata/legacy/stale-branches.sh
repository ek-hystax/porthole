#!/usr/bin/env bash
# Runs "stale-branches" of gh-pr-tools with the arguments after the first one. SETS names
# the recordings that it runs on. It prints the table as todo.sh does. SOURCE says more about
# the code and the time. To make the files again, run this here, with LIB as the lib
# directory of a checkout of gh-pr-tools:
#
#     SETS=stale-branches bash stale-branches.sh "$LIB" > stale-branches.txt
#     SETS=stale-branches-all bash stale-branches.sh "$LIB" --all > stale-branches-all.txt
set -euo pipefail
lib="$1" # the lib directory of gh-pr-tools
shift
sets="$SETS"
source "$(dirname "${BASH_SOURCE[0]}")/tools.sh"

cat > "$work/bin/gh" <<'GH'
#!/usr/bin/env bash
# In place of the gh of tools.sh, which does not know this search. It gives the recorded
# page for a cursor.
set -euo pipefail
[[ "$1 $2 $3" == "api graphql -f" && "$4" == query=* && "$5" == -f && "$7 $8 $9" == "-F n=100 -F" ]]
words() { tr -s ' ' '\n' | sed 's/^type:/is:/' | sort; }
for recording in $RECORDINGS; do
  if [ "cursor=$(jq -r .request.variables.after "$recording")" = "${10}" ]; then
    # Both tools have to search for the same.
    [ "$(jq -r .request.variables.search "$recording" | words)" = "$(words <<<"${6#q=}")" ]
    jq .response.body "$recording"
    exit
  fi
done
echo "fake gh: no recording for ${10}" >&2
exit 1
GH

gh_pr_tools stale-branches "$@" | readable
