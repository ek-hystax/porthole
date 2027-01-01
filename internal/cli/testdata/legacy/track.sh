#!/usr/bin/env bash
# Runs "track" of gh-pr-tools with the arguments after the first one. SETS names the
# recordings that it runs on. It prints a table as todo.sh does, and a document as it is.
# With STATUSES=yes the profile has an account for Jira. SOURCE has the commands.
set -euo pipefail
lib="$1" # the lib directory of gh-pr-tools
shift
sets="$SETS"
source "$(dirname "${BASH_SOURCE[0]}")/tools.sh"
if [[ " $* " == *" --json "* ]]; then
  gh_pr_tools track "$@" | jq .
else
  gh_pr_tools track "$@" | readable
fi
