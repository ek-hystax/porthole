#!/usr/bin/env bash
# Runs "todo" of gh-pr-tools with the arguments after the first one, on the recordings
# of todo-table and todo-table-long, and prints its table, with ␛ in place of the
# escape character and a bar at the end of each line. With STATUSES=yes the profile has an
# account for Jira, which answers with the recording of todo-table-jira. SOURCE has the
# commands.
set -euo pipefail
lib="$1" # the lib directory of gh-pr-tools
shift
sets="todo-table todo-table-long todo-table-jira"
source "$(dirname "${BASH_SOURCE[0]}")/tools.sh"
gh_pr_tools todo --include-drafts "$@" | readable
