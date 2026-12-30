# Runs the rules of gh-pr-tools on checks.cases.json. SOURCE has the command.
include "common";

# Copied from json.jq, which cannot be included, like the two after it.
def uniqKeepOrder:
  reduce .[] as $n ([]; if any(.[]; . == $n) then . else . + [$n] end);

def checkName:
  if (.workflowName // "") != "" and .name then "\(.workflowName) / \(.name)" else (.name // .context // "") end;

def ciOut:
  { state: (ciState | if . == "-" then "none" else . end),
    failedJobs: ([ latestChecks[] | select(ciFail(.)) | checkName | select(. != "") ] | uniqKeepOrder | .[0:20]) };

map({name} + ciOut)
