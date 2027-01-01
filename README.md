# Porthole

Porthole is a command-line tool that shows which pull requests need your attention: the ones waiting for your review, your own that are blocked, and the tickets you track. It reads GitHub and, optionally, Jira.

It ships as one binary for macOS, Linux and Windows. The command is `porthole`, with `prt` as a short alias.

The project is at an early stage. It is not usable yet and nothing is released.

## Comparing with gh-pr-tools

Porthole replaces the `gh` extension `gh-pr-tools`. While the commands are ported, one test runs both tools on a live repo and compares what they print. It needs `gh-pr-tools` installed, a real profile and network access, so `task check` and CI leave it out.

Match the settings of the two tools first, or the check reports the settings as differences:

- Both need a profile with the same name. Porthole reads its profiles from `~/.config/porthole/config.yaml`, or from `porthole/config.yaml` in `XDG_CONFIG_HOME` when that is set. `PORTHOLE_CONFIG` names another file, and has to be an absolute path here. This is enough for a profile that reuses the login of `gh` and has no account for Jira:

  ```yaml
  jira:
    site: https://yourorg.atlassian.net
  profiles:
    backend:
      repo: yourorg/backend
      approval_threshold: 2
  ```

- `gh pr-tools profile show NAME` and `go run . profile show NAME` print what the two profiles hold.
- The repo, org, approval threshold, watched logins and Jira settings have to be the same.
- Both need a Jira site, with an account or without one. When there is none, `gh-pr-tools` still prints its two Jira columns, and Porthole leaves them out.
- With an account for Jira, the profile of `gh-pr-tools` also needs a `JIRA_CLOUD_ID`, or it can show "-" where Porthole shows a status. Porthole looks the ID up in each run. When `gh pr-tools profile show NAME` prints none, `gh pr-tools -p NAME profile set jira-site SITE` looks it up and stores it, if the profile has a token. A token that is only in `JIRA_API_TOKEN` is not enough for that.
- `telegram_handles` has to name the same people as `gh pr-tools tg list`, with GitHub's upper and lower case in `gh-pr-tools`, because `prd` shows them.
- `gh-pr-tools` prints the username as its profile has it, so write it there with GitHub's upper and lower case.
- Both have to use the same GitHub account. `gh-pr-tools` uses the account that is active in `gh`. A token or a `user` in Porthole's config file can lead to another one.
- Leave `include_drafts`, `short_links` and `short_labels` out of Porthole's preferences, because `gh-pr-tools` has no such settings.
- Leave `track` out of the profile too, or the two tools follow different PRs.

Then run:

```sh
GH_PR_TOOLS_TEAM_CACHE=0 PORTHOLE_PARITY_PROFILE=NAME task parity
```

The first variable turns off the cache that `gh-pr-tools` has for the members of your teams. Porthole starts each run with an empty one of its own.

To compare `track` for PRs and tickets that you name, put them in `PORTHOLE_PARITY_TRACK`, with a space between them:

```sh
GH_PR_TOOLS_TEAM_CACHE=0 PORTHOLE_PARITY_PROFILE=NAME PORTHOLE_PARITY_TRACK="1154 PROJ-123" task parity
```

Choose some that are merged, closed and open. A run without this variable does not cover named PRs, which both tools look up in another way than the open ones.

It runs the old tool, the new one and the old one again, for each command line in `internal/parity/cases.go`. The result of each is one of these:

- `PASS` with "same". If differences were skipped, the report names each one, with the reason why it is allowed and where it was, such as the PRs or the columns. A run only proves what the live data has: when no open PR asks a team of yours without asking you by name, "same" says nothing about such PRs.
- `FAIL` with a diff, or with the error of the tool that failed.
- `SKIP`, when the live data changed during the first try and three more. Nothing was compared, so run it again.

A table is compared as text, with its spaces and without colours and links. `gh-pr-tools` counts characters to line up its columns, and Porthole counts how much room they take on the screen. So a title with an emoji or with wide characters, such as Chinese ones, shows as a difference in the spaces.

`gh-pr-tools` loses every review thread in `track --json` when the PRs are more text than the system allows for one argument. Its own error for that is "Argument list too long". The report then names the PRs whose threads were not compared. The case with `--limit 20` compares them for fewer PRs. In a repo with still more text, its table can lose them too. Every thread column has "-" then, and the check fails.

For a PR that you name, and whose author has deleted their account, the table of `gh-pr-tools` has "null" as the author. Porthole has "ghost", as both documents do.

For a PR that you name, `gh-pr-tools` also leaves out the reviews by deleted accounts. Porthole counts them, as both tools do in `todo` and `mine`. So `gh-pr-tools` can say "Awaiting Approval" where Porthole says "Approved (stale)", when such an account has approved an older commit. When it has requested changes, `gh-pr-tools` can say "Approved" where Porthole says "Awaiting Approval". The approvals in the document differ in the same way.

A check can fail and then have a newer run without a start time. `gh` gives that run the year 1, so `gh-pr-tools` takes it for the oldest and says `fail`. Porthole takes it for the newest and says `pending`. This is rare: GitHub gives most runs a start time while they are still in the queue.

In the summary of `prd`, Porthole makes the addresses of the PR and of the Jira ticket links, and `gh-pr-tools` prints them bare. The text is the same, so the comparison does not show it.

`prd` needs a PR, so its cases are not in `internal/parity/cases.go`. They are for open PRs of the repo that `gh pr-tools todo` lists, by number, one of each kind: the approvals, a request for changes, other reviews, a request to you and a ticket make the kind. The list does not say which teams are asked for a review, so a PR that asks a team is only compared when it is picked for another reason. When the list is empty or fails, the check fails and still compares the other commands.

`stale-branches` leaves out a PR that is open again, because its branch is in use. GitHub's search can find such a PR as closed for a while. `gh-pr-tools` lists it then, with "-" as the time it was closed, and counts it in the line above the table. So the two can differ shortly after someone has opened a PR again.

`stale-branches` also links the number and the URL of each PR, and `gh-pr-tools` does not. The comparison leaves out links, so this does not show as a difference.

The report can hold private titles and logins. It goes to the terminal only. Do not paste it into an issue or a commit.

## Licence

MIT. See [LICENSE](LICENSE).
