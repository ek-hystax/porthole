# Porthole

Porthole is a command-line tool that shows which pull requests need your attention: the ones waiting for your review, your own that are blocked, and the tickets you track. It reads GitHub and, optionally, Jira.

It ships as one binary for macOS, Linux and Windows. The command is `porthole`, with `prt` as a short alias.

The project is at an early stage. It is not usable yet and nothing is released.

## Comparing with gh-pr-tools

Porthole replaces the `gh` extension `gh-pr-tools`. While the commands are ported, one test runs both tools on a live repo and compares what they print. It needs `gh-pr-tools` installed, a real profile and network access, so `task check` and CI leave it out.

Match the settings of the two tools first, or the check reports the settings as differences:

- Both need a profile with the same name. Porthole reads its profiles from `~/.config/porthole/config.yaml`, or from `porthole/config.yaml` in `XDG_CONFIG_HOME` when that is set. `PORTHOLE_CONFIG` names another file, and has to be an absolute path here. This is enough for a profile that reuses the login of `gh`:

  ```yaml
  profiles:
    backend:
      repo: yourorg/backend
      approval_threshold: 2
  ```

- `gh pr-tools profile show NAME` and `go run . profile show NAME` print what the two profiles hold.
- The repo, org, approval threshold, watched logins and Jira settings have to be the same.
- `gh-pr-tools` prints the username as its profile has it, so write it there with GitHub's upper and lower case.
- Both have to use the same GitHub account. `gh-pr-tools` uses the account that is active in `gh`. A token or a `user` in Porthole's config file can lead to another one.
- Leave `include_drafts` out of Porthole's preferences, because `gh-pr-tools` has no such setting.

Then run:

```sh
GH_PR_TOOLS_TEAM_CACHE=0 PORTHOLE_PARITY_PROFILE=NAME task parity
```

The first variable makes `gh-pr-tools` ask for the members of your teams again. Otherwise it uses a list that can be an hour old.

It runs the old tool, the new one and the old one again, for each command line in `internal/parity/cases.go`. The result of each is one of these:

- `PASS` with "same". If differences were skipped, the report names each one, with the reason why it is allowed and the PRs it is on. Check each PR under "requests of a team" on GitHub before you count the run as a match: a team of yours has to be asked, and not you by name. The check cannot tell the two apart, so a PR that Porthole lost by mistake is listed there too.
- `FAIL` with a diff, or with the error of the tool that failed.
- `SKIP`, when the live data changed during the first try and three more. Nothing was compared, so run it again.

The report can hold private titles and logins. It goes to the terminal only. Do not paste it into an issue or a commit.

## Licence

MIT. See [LICENSE](LICENSE).
