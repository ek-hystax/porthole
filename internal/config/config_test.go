package config_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/ek-hystax/porthole/internal/config"
)

// load writes text to a config.yaml in a temporary directory and loads it.
func load(t *testing.T, text string) (*config.File, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return config.Load(path)
}

// settings loads text and resolves one profile.
func settings(t *testing.T, text, profile string, flags config.Flags, env map[string]string) config.Settings {
	t.Helper()
	file, err := load(t, text)
	if err != nil {
		t.Fatalf("Load() = %v", err)
	}
	p, err := file.Profile(profile)
	if err != nil {
		t.Fatalf("Profile(%q) = %v", profile, err)
	}
	return p.Settings(flags, getenv(env))
}

func getenv(env map[string]string) func(string) string {
	return func(name string) string { return env[name] }
}

const fullFile = `
github:
  token: fake-github-token

jira:
  site: https://yourorg.atlassian.net
  email: you@example.com
  token: fake-jira-token

preferences:
  include_drafts: true
  short_links: true
  short_labels: true
  watch_interval: 10m
  team_cache: 0

telegram_handles:
  some-login: some_handle

profiles:
  backend:
    repo: yourorg/backend
    org: otherorg
    username: your-login
    jira_prefix: PROJ
    approval_threshold: 2
    thread_watch_users: [some-bot]
    track: [PROJ-123, 4512]
  small:
    repo: yourorg/small
`

func TestSettingsHoldEveryValueInTheFile(t *testing.T) {
	t.Parallel()
	want := config.Settings{
		Profile:           "backend",
		Repo:              "yourorg/backend",
		Org:               "otherorg",
		Username:          "your-login",
		JiraPrefix:        "PROJ",
		ApprovalThreshold: 2,
		ThreadWatchUsers:  []string{"some-bot"},
		Track:             []string{"PROJ-123", "4512"},
		GitHub:            config.GitHub{Token: "fake-github-token"},
		GitHubTokenSource: config.TokenFromConfig,
		Jira:              config.Jira{Site: "https://yourorg.atlassian.net", Email: "you@example.com", Token: "fake-jira-token"},
		JiraTokenSource:   config.TokenFromConfig,
		IncludeDrafts:     true,
		ShortLinks:        true,
		ShortLabels:       true,
		WatchInterval:     10 * time.Minute,
		TeamCache:         0,
		TelegramHandles:   map[string]string{"some-login": "some_handle"},
	}
	got := settings(t, fullFile, "backend", config.Flags{}, nil)
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("Settings() (-want +got):\n%s", diff)
	}
}

func TestSettingsFallBackToDefaults(t *testing.T) {
	t.Parallel()
	want := config.Settings{
		Profile:           "backend",
		Repo:              "yourorg/backend",
		Org:               "yourorg",
		ApprovalThreshold: 1,
		WatchInterval:     5 * time.Minute,
		TeamCache:         time.Hour,
	}
	got := settings(t, "profiles: {backend: {repo: yourorg/backend}}", "backend", config.Flags{}, nil)
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("Settings() (-want +got):\n%s", diff)
	}
}

func TestAKeyWithNoValueCountsAsNotSet(t *testing.T) {
	t.Parallel()
	const text = `
github:
  token: fake-top-token
  user:
preferences:
telegram_handles:
profiles:
  backend:
    repo: yourorg/backend
    username: ""
    approval_threshold:
    track:
    github:
`
	got := settings(t, text, "backend", config.Flags{}, nil)
	if got.Username != "" || got.ApprovalThreshold != 1 || got.Track != nil || got.GitHub.Token != "fake-top-token" {
		t.Errorf("Settings() = %+v, want the defaults and the top-level github block", got)
	}
}

func TestPrecedence(t *testing.T) {
	t.Parallel()
	const (
		profile = "profiles:\n  backend:\n    repo: yourorg/backend\n"
		drafts  = "preferences:\n  include_drafts: true\n"
		top     = "github: {token: fake-top}\njira: {token: fake-top}\n"
		own     = "    github: {token: fake-profile}\n    jira: {token: fake-profile}\n"
	)
	yes, no := true, false
	hour := time.Hour

	t.Run("include_drafts", func(t *testing.T) {
		t.Parallel()
		tests := map[string]struct {
			file string
			flag *bool
			want bool
		}{
			"default":                      {profile, nil, false},
			"top level beats default":      {drafts + profile, nil, true},
			"flag beats default":           {profile, &yes, true},
			"false flag beats a true file": {drafts + profile, &no, false},
		}
		for name, tt := range tests {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				got := settings(t, tt.file, "backend", config.Flags{IncludeDrafts: tt.flag}, nil).IncludeDrafts
				if got != tt.want {
					t.Errorf("IncludeDrafts = %t, want %t", got, tt.want)
				}
			})
		}
	})

	t.Run("other flags beat the file", func(t *testing.T) {
		t.Parallel()
		got := settings(t, fullFile, "backend", config.Flags{ShortLinks: &no, ShortLabels: &no, WatchInterval: &hour}, nil)
		if got.ShortLinks || got.ShortLabels || got.WatchInterval != time.Hour {
			t.Errorf("ShortLinks, ShortLabels, WatchInterval = %t, %t, %s, want false, false, 1h",
				got.ShortLinks, got.ShortLabels, got.WatchInterval)
		}
	})

	t.Run("tokens", func(t *testing.T) {
		t.Parallel()
		tests := map[string]struct {
			file       string
			env        map[string]string
			wantGitHub config.Token
			wantJira   config.Token
			jiraSource config.TokenSource
		}{
			"default":                    {profile, nil, "", "", ""},
			"top level beats default":    {top + profile, nil, "fake-top", "fake-top", config.TokenFromConfig},
			"profile beats top level":    {top + profile + own, nil, "fake-profile", "fake-profile", config.TokenFromProfile},
			"environment beats profile":  {top + profile + own, map[string]string{"GH_TOKEN": "fake-env", "JIRA_API_TOKEN": "fake-env"}, "fake-env", "fake-env", config.TokenFromEnvironment},
			"GITHUB_TOKEN beats profile": {top + profile + own, map[string]string{"GITHUB_TOKEN": "fake-env"}, "fake-env", "fake-profile", config.TokenFromProfile},
			"GH_TOKEN beats GITHUB_TOKEN": {
				profile, map[string]string{"GH_TOKEN": "fake-first", "GITHUB_TOKEN": "fake-second"}, "fake-first", "", "",
			},
		}
		for name, tt := range tests {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				got := settings(t, tt.file, "backend", config.Flags{}, tt.env)
				if got.GitHub.Token != tt.wantGitHub || got.Jira.Token != tt.wantJira {
					t.Errorf("tokens = %q, %q, want %q, %q",
						string(got.GitHub.Token), string(got.Jira.Token), string(tt.wantGitHub), string(tt.wantJira))
				}
				if got.JiraTokenSource != tt.jiraSource {
					t.Errorf("the Jira token comes from %q, want %q", got.JiraTokenSource, tt.jiraSource)
				}
			})
		}
	})

	t.Run("a token in the environment replaces the gh account", func(t *testing.T) {
		t.Parallel()
		got := settings(t, "github: {user: work-login}\n"+profile, "backend", config.Flags{}, map[string]string{"GH_TOKEN": "fake-env"})
		if want := (config.GitHub{Token: "fake-env"}); got.GitHub != want {
			t.Errorf("GitHub = %+v, want only the token from the environment", got.GitHub)
		}
	})
}

func TestAProfileBlockReplacesTheTopLevelOneWhole(t *testing.T) {
	t.Parallel()
	const top = `
github: {token: fake-top}
jira: {site: https://top.atlassian.net, email: top@example.com, token: fake-top}
profiles:
  backend:
    repo: yourorg/backend
`
	tests := map[string]struct {
		blocks     string
		wantGitHub config.GitHub
		wantJira   config.Jira
	}{
		"no block": {
			"",
			config.GitHub{Token: "fake-top"},
			config.Jira{Site: "https://top.atlassian.net", Email: "top@example.com", Token: "fake-top"},
		},
		"a partial block takes nothing from the top level": {
			"    github: {user: work-login}\n    jira: {email: own@example.com}\n",
			config.GitHub{User: "work-login"},
			config.Jira{Email: "own@example.com"},
		},
		"an empty block clears the top level": {
			"    github: {}\n    jira: {}\n",
			config.GitHub{},
			config.Jira{},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := settings(t, top+tt.blocks, "backend", config.Flags{}, nil)
			if diff := cmp.Diff(tt.wantGitHub, got.GitHub); diff != "" {
				t.Errorf("GitHub (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(tt.wantJira, got.Jira); diff != "" {
				t.Errorf("Jira (-want +got):\n%s", diff)
			}
		})
	}
}

func TestLoadReportsProblemsByLine(t *testing.T) {
	t.Parallel()
	const profile = "profiles:\n  backend:\n    repo: yourorg/backend\n"
	tests := map[string]struct {
		file string
		want []string
	}{
		"two unknown keys and a wrong type": {
			"github:\n  tokn: fake-secret\nprofiles:\n  backend:\n    repo: yourorg/backend\n    approval_threshold: fake-secret\n    approvl: fake-secret\n",
			[]string{
				`config.yaml:2: unknown key "tokn", expected one of: token, user`,
				`config.yaml:6: "approval_threshold" must be a whole number`,
				`config.yaml:7: unknown key "approvl", expected one of: repo, org, username, jira_prefix, approval_threshold, thread_watch_users, track, github, jira`,
			},
		},
		"unknown top-level key": {
			"gihub: {}\n" + profile,
			[]string{`config.yaml:1: unknown key "gihub", expected one of: github, jira, preferences, telegram_handles, profiles`},
		},
		"a key that may be a misplaced token is not printed": {
			"github: {fake-secret-0123456789: }\n" + profile,
			[]string{"config.yaml:1: unknown key, expected one of: token, user"},
		},
		"duplicate keys": {
			"github:\n  token: fake-secret\n  token: fake-secret\n" + profile + "  backend: {repo: a/b}\n",
			[]string{
				`config.yaml:3: "token" is already set on line 2`,
				`config.yaml:7: "backend" is already set on line 5`,
			},
		},
		"wrong types": {
			"github: fake-secret\n" +
				"jira:\n  token: [fake-secret]\n" +
				"preferences:\n  include_drafts: fake-secret\n  watch_interval: [1m]\n" +
				"telegram_handles: [fake-secret]\n" +
				"profiles:\n  backend:\n    repo: yourorg/backend\n    track: fake-secret\n    thread_watch_users: [{a: fake-secret}]\n",
			[]string{
				`config.yaml:1: "github" must hold "key: value" lines`,
				`config.yaml:3: "token" must be a single value`,
				`config.yaml:5: "include_drafts" must be true or false`,
				`config.yaml:6: "watch_interval" must be a duration such as 5m or 1h30m`,
				`config.yaml:7: "telegram_handles" must hold "key: value" lines`,
				`config.yaml:11: "track" must be a list such as [first, second]`,
				`config.yaml:12: "thread_watch_users" item 1 must be text or a whole number`,
			},
		},
		"a file that is a list": {
			"- fake-secret\n",
			[]string{`config.yaml:1: the file must hold "key: value" lines`},
		},
		"values that load but make no sense": {
			"github:\n  token: fake-secret\n  user: work-login\n" +
				"preferences:\n  watch_interval: 9s\n  team_cache: 300\n" +
				"profiles:\n" +
				"  a: {repo: https://github.com/yourorg/backend}\n" +
				"  b: {repo: backend, approval_threshold: 0}\n" +
				"  c: {org: yourorg}\n" +
				"  d:\n" +
				"  f: {rep: yourorg/f, approval_threshold: 0}\n" +
				"  g: [yourorg/g]\n" +
				"  h: {repo: [yourorg/h]}\n" +
				"  e: {repo: yourorg/e, github: {user: x, token: fake-secret}}\n",
			[]string{
				`config.yaml:3: "github" takes "token" or "user", not both`,
				`config.yaml:5: "watch_interval" must be 10s or longer`,
				`config.yaml:6: "team_cache" must be a duration such as 5m or 1h30m`,
				`config.yaml:8: "repo" must look like owner/name`,
				`config.yaml:9: "repo" must look like owner/name`,
				`config.yaml:9: "approval_threshold" must be 1 or more`,
				`config.yaml:10: "repo" is missing from this profile`,
				`config.yaml:11: "repo" is missing from this profile`,
				`config.yaml:12: unknown key "rep", expected one of: repo, org, username, jira_prefix, approval_threshold, thread_watch_users, track, github, jira`,
				`config.yaml:12: "approval_threshold" must be 1 or more`,
				`config.yaml:12: "repo" is missing from this profile`,
				`config.yaml:13: "g" must hold "key: value" lines`,
				`config.yaml:14: "repo" must be a single value`,
				`config.yaml:15: "github" takes "token" or "user", not both`,
			},
		},
		"text that YAML reads as another type": {
			"profiles:\n  backend:\n    repo: yourorg/backend\n    username: true\n    jira_prefix: 1.5\n    track: [4512, 1.5]\n    approval_threshold: 2.0\n",
			[]string{
				`config.yaml:4: "username" must be text, put quotes around it`,
				`config.yaml:5: "jira_prefix" must be text, put quotes around it`,
				`config.yaml:6: "track" item 2 must be text or a whole number`,
				`config.yaml:7: "approval_threshold" must be a whole number`,
			},
		},
		"a repo that ends in .git": {
			"profiles: {backend: {repo: yourorg/backend.git}}\n",
			[]string{`config.yaml:1: "repo" must not end in .git`},
		},
		"secrets where profile show would print them": {
			"github: {user: ghp_fake-secret-that-is-40-characters-long}\njira: {site: \"https://me:fake-secret@yourorg.atlassian.net\"}\n" + profile,
			[]string{
				`config.yaml:1: "user" must be a GitHub login`,
				`config.yaml:2: "site" must be an https address such as https://yourorg.atlassian.net, without a login or anything after a ? or #`,
			},
		},
		"a token in every setting that profile show prints": {
			"jira:\n  site: fake-secret\n  email: fake-secret\n" +
				"telegram_handles:\n  some-login: \"1234:fake-secret\"\n  ghp_fake-secret-that-is-40-characters-long: x\n" +
				"profiles:\n  backend:\n    repo: yourorg/backend\n" +
				"    org: ghp_fake-secret-that-is-40-characters-long\n" +
				"    jira_prefix: fake-secret\n" +
				"    thread_watch_users: [ghp_fake-secret-that-is-40-characters-long]\n" +
				"    track: [fake-secret]\n",
			[]string{
				`config.yaml:2: "site" must be an https address such as https://yourorg.atlassian.net, without a login or anything after a ? or #`,
				`config.yaml:3: "email" must be an email address`,
				`config.yaml:5: "some-login" must be a Telegram username without the @`,
				`config.yaml:6: each key here must be a GitHub login`,
				`config.yaml:10: "org" must be the login of a GitHub organization or user`,
				`config.yaml:11: "jira_prefix" must be a Jira project key such as PROJ`,
				`config.yaml:12: "thread_watch_users" item 1 must be a GitHub login`,
				`config.yaml:13: "track" item 1 must be a PR number, a PR link or a Jira ticket`,
			},
		},
		"a token in the query of the site": {
			"jira: {site: \"https://yourorg.atlassian.net/?token=fake-secret\"}\n" + profile,
			[]string{`config.yaml:1: "site" must be an https address such as https://yourorg.atlassian.net, without a login or anything after a ? or #`},
		},
		"an alias to a token in the wrong place": {
			"jira:\n  token: &t fake-secret\n  email: *t\n" + profile,
			[]string{`config.yaml:3: "email" must be an email address`},
		},
		"a token that looks like a login": {
			"jira: {token: &t fakeSecret0123456789abcd}\n" +
				"telegram_handles:\n  some-login: *t\n  fakeSecret0123456789abcd: x\n" +
				"profiles:\n" +
				"  backend:\n    repo: yourorg/fakeSecret0123456789abcd\n    org: *t\n    username: fakeSecret0123456789abcd\n" +
				"    thread_watch_users: [some-bot, *t]\n" +
				"    jira: {site: https://x.example.com/fakeSecret0123456789abcd}\n" +
				"  fakeSecret0123456789abcd: {repo: yourorg/web}\n",
			[]string{
				`config.yaml:3: "some-login" holds a token. Tokens belong only in "token"`,
				`config.yaml:4: this key holds a token. Tokens belong only in "token"`,
				`config.yaml:7: "repo" holds a token. Tokens belong only in "token"`,
				`config.yaml:8: "org" holds a token. Tokens belong only in "token"`,
				`config.yaml:9: "username" holds a token. Tokens belong only in "token"`,
				`config.yaml:10: "thread_watch_users" item 2 holds a token. Tokens belong only in "token"`,
				`config.yaml:11: "site" holds a token. Tokens belong only in "token"`,
				`config.yaml:12: this profile name holds a token. Tokens belong only in "token"`,
			},
		},
		"a token with a known form": {
			"profiles:\n  backend:\n    repo: yourorg/ghp_fakeSecret0123456789abcdefghijklmnopqrst\n",
			[]string{`config.yaml:3: "repo" holds a token. Tokens belong only in "token"`},
		},
		"a username that is too long": {
			profile + "    username: fake-secret-0123456789-0123456789-0123456789\n",
			[]string{`config.yaml:4: "username" must be a GitHub login`},
		},
		"a site without https": {
			"jira: {site: http://yourorg.atlassian.net}\n" + profile,
			[]string{`config.yaml:1: "site" must be an https address such as https://yourorg.atlassian.net, without a login or anything after a ? or #`},
		},
		"profile names": {
			"profiles:\n  ghp_fake-secret-that-is-40-characters-long: {repo: a/b}\n  \"two\\nlines\": {repo: a/b}\n",
			[]string{
				"config.yaml:2: a profile name must have only letters, digits, ., _ and -, and at most 39 characters",
				"config.yaml:3: a profile name must have only letters, digits, ., _ and -, and at most 39 characters",
			},
		},
		"other YAML types": {
			"github: {token: !!binary ZmFrZQ==}\npreferences: {watch_interval: !!binary 5m}\n" + profile + "    org: 2026-01-31\n    track: [!x PROJ-1]\n",
			[]string{
				`config.yaml:1: "token" must be text, put quotes around it`,
				`config.yaml:2: "watch_interval" must be a duration such as 5m or 1h30m`,
				`config.yaml:6: "org" must be text, put quotes around it`,
				`config.yaml:7: "track" item 1 must be text or a whole number`,
			},
		},
		"the same problem twice on a line": {
			"profiles: {a: {repo: o/a, approval_threshold: 0}, b: {repo: o/b, approval_threshold: 0, track: [bad one, 12, worse one]}}\n",
			[]string{
				`config.yaml:1: "approval_threshold" must be 1 or more`,
				`config.yaml:1: "approval_threshold" must be 1 or more`,
				`config.yaml:1: "track" item 1 must be a PR number, a PR link or a Jira ticket`,
				`config.yaml:1: "track" item 3 must be a PR number, a PR link or a Jira ticket`,
			},
		},
		"a user before a token": {
			"github:\n  user: x\n  token: fake-secret\n" + profile,
			[]string{`config.yaml:3: "github" takes "token" or "user", not both`},
		},
		"a YAML version": {
			"%YAML 1.2\n---\n" + profile,
			[]string{"config.yaml:1: remove the line that starts with %YAML"},
		},
		"an alias to a token as a key": {
			"github:\n  token: &t fakesecret\n  *t : x\n" + profile,
			[]string{"config.yaml:3: a key must be plain text"},
		},
		"quoted text for a boolean": {
			"preferences: {include_drafts: \"yes\", short_links: 'on', short_labels: \"true\"}\n" + profile,
			[]string{
				`config.yaml:1: "include_drafts" must be true or false`,
				`config.yaml:1: "short_links" must be true or false`,
				`config.yaml:1: "short_labels" must be true or false`,
			},
		},
		"blank list items": {
			profile + "    thread_watch_users: [\"\"]\n    track: [\" \"]\n",
			[]string{
				`config.yaml:4: "thread_watch_users" item 1 must be a GitHub login`,
				`config.yaml:5: "track" item 1 must be a PR number, a PR link or a Jira ticket`,
			},
		},
		"a repo of the wrong type is not also missing": {
			"profiles: {backend: {repo: true}}\n",
			[]string{`config.yaml:1: "repo" must be text, put quotes around it`},
		},
		"a problem in a block that is used twice": {
			"profiles:\n  a:\n    repo: yourorg/a\n    jira: &work\n      emial: fake-secret\n  b:\n    repo: yourorg/b\n    jira: *work\n",
			[]string{`config.yaml:5: unknown key "emial", expected one of: site, email, token`},
		},
		"secrets in the place of a name": {
			"telegram_handles: {fake-secret-0123456789: []}\nprofiles: {fake-secret-0123456789: 1}\n",
			[]string{
				"config.yaml:1: this key must be a single value",
				`config.yaml:2: this key must hold "key: value" lines`,
			},
		},
		"problems inside a duplicate block": {
			"github: {token: fake-secret}\ngithub: {tokn: fake-secret}\n" + profile,
			[]string{
				`config.yaml:2: "github" is already set on line 1`,
				`config.yaml:2: unknown key "tokn", expected one of: token, user`,
			},
		},
		"problems out of file order": {
			"profiles:\n  backend:\n    approval_threshold: 0\n",
			[]string{
				`config.yaml:2: "repo" is missing from this profile`,
				`config.yaml:3: "approval_threshold" must be 1 or more`,
			},
		},
		"a merge key": {
			"jira: &work {email: you@example.com}\nprofiles:\n  backend:\n    repo: yourorg/backend\n    jira: {<<: *work}\n",
			[]string{`config.yaml:5: "<<" is not supported here, write the settings out`},
		},
		"a merge key that brings in the repo": {
			"profiles:\n  a: &a {repo: yourorg/a}\n  b: {<<: *a}\n",
			[]string{`config.yaml:3: "<<" is not supported here, write the settings out`},
		},
		"a profile without a name": {
			"profiles: {\"\": {repo: yourorg/backend}}\n",
			[]string{"config.yaml:1: a profile needs a name"},
		},
		"bytes that are not text": {
			"github: {token: \xff}\n",
			[]string{"config.yaml: the file has characters that are not text. Save it as UTF-8"},
		},
		"negative team cache": {
			"preferences: {team_cache: -1h}\n" + profile,
			[]string{`config.yaml:1: "team_cache" must be 0 or longer`},
		},
		"missing space after the colon": {
			"github:\n  token:fake-secret\n  user: x\n",
			[]string{`config.yaml:3: a ":" is out of place on this line or above it. Put a space after the colon of each key, and quotes around a value that contains ": "`},
		},
		"tab indentation": {
			"github:\n\ttoken: fake-secret\n",
			[]string{"config.yaml:2: a character here is not allowed. Indent with spaces and not tabs, and put quotes around a value that starts with @, % or `"},
		},
		"value starting with an asterisk": {
			"github:\n  token: *fake-secret\n",
			[]string{"config.yaml:2: put quotes around a value that starts with *"},
		},
		"unclosed quote": {
			"github:\n  token: \"fake-secret\n",
			[]string{"config.yaml:2: the quoted value that starts here is not closed, or has a \\ that needs doubling"},
		},
		"other broken YAML": {
			"profiles: [\n",
			[]string{"config.yaml:2: this is not valid YAML. Check the indentation, quotes and brackets here and above"},
		},
		"two documents": {
			"github: {}\n---\n" + profile,
			[]string{`config.yaml:2: the file must hold one YAML document, remove this "---" and merge what is below it`},
		},
		"two documents and a problem in the first": {
			"github: {tokn: fake-secret}\n---\n" + profile,
			[]string{
				`config.yaml:1: unknown key "tokn", expected one of: token, user`,
				`config.yaml:2: the file must hold one YAML document, remove this "---" and merge what is below it`,
			},
		},
		"a second document that is not YAML": {
			"github: {tokn: fake-secret}\n---\nprofiles: [\n",
			[]string{
				`config.yaml:1: unknown key "tokn", expected one of: token, user`,
				"config.yaml:4: this is not valid YAML. Check the indentation, quotes and brackets here and above",
			},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := load(t, tt.file)
			invalid, ok := errors.AsType[*config.InvalidError](err)
			if !ok {
				t.Fatalf("Load() = %v, want an InvalidError", err)
			}
			got := strings.Split(invalid.Error(), "\n")
			if diff := cmp.Diff(tt.want, got[1:]); diff != "" {
				t.Errorf("problems (-want +got):\n%s", diff)
			}
			if strings.Contains(err.Error(), "fake-secret") || strings.Contains(strings.ToLower(err.Error()), "fakesecret") {
				t.Errorf("the error prints a value from the file: %v", err)
			}
		})
	}
}

func TestLoadReportsAnEmptyFile(t *testing.T) {
	t.Parallel()
	for name, text := range map[string]string{
		"no bytes":       "",
		"only a comment": "# later\n",
		"only a marker":  "---\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if _, err := load(t, text); !errors.Is(err, config.ErrEmpty) {
				t.Errorf("Load() = %v, want ErrEmpty", err)
			}
		})
	}
}

func TestLoadReadsWindowsLineEndingsAndAByteOrderMark(t *testing.T) {
	t.Parallel()
	text := "\ufeff" + strings.ReplaceAll(fullFile, "\n", "\r\n")
	if got := settings(t, text, "backend", config.Flags{}, nil).Repo; got != "yourorg/backend" {
		t.Errorf("Repo = %q, want yourorg/backend", got)
	}
}

func TestLoadTrimsText(t *testing.T) {
	t.Parallel()
	const text = `
github:
  token: |
    fake-token
profiles:
  backend:
    repo: yourorg/backend
    thread_watch_users: [" some-bot "]
`
	got := settings(t, text, "backend", config.Flags{}, nil)
	if token := string(got.GitHub.Token); token != "fake-token" {
		t.Errorf("GitHub.Token = %q, want it without the line break", token)
	}
	if diff := cmp.Diff([]string{"some-bot"}, got.ThreadWatchUsers); diff != "" {
		t.Errorf("ThreadWatchUsers (-want +got):\n%s", diff)
	}
}

func TestLoadAcceptsEveryFormOfASetting(t *testing.T) {
	t.Parallel()
	for name, setting := range map[string]string{
		"PR number":              "track: [4512]",
		"PR number with a #":     `track: ["#4512"]`,
		"ticket":                 "track: [PROJ-123]",
		"PR link":                "track: [https://github.com/yourorg/backend/pull/4512]",
		"PR link to a tab":       "track: [https://github.com/yourorg/backend/pull/4512/files]",
		"PR link to a comment":   `track: ["https://github.com/yourorg/backend/pull/4512#discussion_r123"]`,
		"PR link without https":  "track: [github.com/yourorg/backend/pull/4512]",
		"largest PR number":      "track: [2147483647]",
		"bot with its suffix":    `thread_watch_users: ["some-bot[bot]"]`,
		"login that is a number": "username: 12345",
		"managed user as org":    "org: some-login_corp",
		"Jira prefix with digit": "jira_prefix: AB2",
		"PR link to a commit":    "track: [https://github.com/yourorg/backend/pull/4512/commits/0123456789012345678901234567890123456789]",
		"site with a path":       "jira: {site: https://jira.example.com/jira/}",
		"email with a plus":      "jira: {email: you+jira@example.com}",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if _, err := load(t, "profiles:\n  backend:\n    repo: yourorg/backend\n    "+setting+"\n"); err != nil {
				t.Errorf("Load() = %v", err)
			}
		})
	}
}

func TestTrackKeepsOnlyThePRPartOfALink(t *testing.T) {
	t.Parallel()
	const want = "https://github.com/yourorg/backend/pull/12"
	for _, link := range []string{
		want,
		want + "/files#diff-0123456789012345678901234567890123456789012345678901234567890123",
		want + "?token=fake",
		"www.github.com/yourorg/backend/pull/12/",
		"HTTPS://GitHub.com/yourorg/backend/pull/12",
	} {
		got := settings(t, "profiles: {backend: {repo: yourorg/backend, track: ['"+link+"']}}", "backend", config.Flags{}, nil).Track
		if diff := cmp.Diff([]string{want}, got); diff != "" {
			t.Errorf("Track for %s (-want +got):\n%s", link, diff)
		}
	}
}

func TestTrackKeepsOnlyTheKeyOfALinkToATicket(t *testing.T) {
	t.Parallel()
	for _, link := range []string{
		"https://yourorg.atlassian.net/browse/PROJ-12",
		"https://someone:fake-token@yourorg.atlassian.net/browse/PROJ-12/?focusedId=1#comment",
		"https://yourorg.atlassian.net/jira/software/projects/PROJ/boards/1?selectedIssue=PROJ-12&token=fake",
	} {
		got := settings(t, "profiles: {backend: {repo: yourorg/backend, track: ['"+link+"']}}", "backend", config.Flags{}, nil).Track
		if diff := cmp.Diff([]string{"PROJ-12"}, got); diff != "" {
			t.Errorf("Track for %s (-want +got):\n%s", link, diff)
		}
	}
}

// For a negative number, GitHub refuses the whole query, with all the other PRs in it.
func TestTrackRefusesWhatIsNoPRNumber(t *testing.T) {
	t.Parallel()
	for _, entry := range []string{"0", "-5", "#-5", "0160", "2147483648", "https://github.com/yourorg/backend/pull/2147483648", "https://github.com/yourorg/backend/issues/12"} {
		if got, ok := config.TrackEntry(entry); ok {
			t.Errorf("TrackEntry(%q) = %q, want it refused", entry, got)
		}
	}
}

func TestSettingsShareNoData(t *testing.T) {
	t.Parallel()
	file, err := load(t, fullFile)
	if err != nil {
		t.Fatal(err)
	}
	p, err := file.Profile("backend")
	if err != nil {
		t.Fatal(err)
	}
	first := p.Settings(config.Flags{}, getenv(nil))
	first.Track[0], first.ThreadWatchUsers[0], first.TelegramHandles["some-login"] = "x", "x", "x"
	second := p.Settings(config.Flags{}, getenv(nil))
	if second.Track[0] == "x" || second.ThreadWatchUsers[0] == "x" || second.TelegramHandles["some-login"] == "x" {
		t.Errorf("Settings() = %+v, want it without the changes to an earlier result", second)
	}
}

func TestLoadFollowsYAMLAliases(t *testing.T) {
	t.Parallel()
	const text = `
jira: &work {site: https://work.atlassian.net}
profiles:
  backend: {repo: yourorg/backend, jira: *work}
`
	if got := settings(t, text, "backend", config.Flags{}, nil).Jira.Site; got != "https://work.atlassian.net" {
		t.Errorf("Jira.Site = %q, want the site of the aliased block", got)
	}
}

func TestProfiles(t *testing.T) {
	t.Parallel()
	file, err := load(t, "profiles:\n  web: {repo: YourOrg/Web}\n  api: {repo: yourorg/api}\n  fork: {repo: yourorg/web}\n")
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff([]string{"api", "fork", "web"}, file.Profiles()); diff != "" {
		t.Errorf("Profiles() (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"fork", "web"}, file.ProfilesFor("yourorg/WEB")); diff != "" {
		t.Errorf("ProfilesFor() ignores case (-want +got):\n%s", diff)
	}
	if _, err := file.Profile("nope"); err == nil || !strings.Contains(err.Error(), `"nope"`) {
		t.Errorf("Profile(nope) = %v, want an error that names it", err)
	}
}

func TestATokenPrintsWithoutItsValue(t *testing.T) {
	t.Parallel()
	got := settings(t, fullFile, "backend", config.Flags{}, nil)
	for _, format := range []string{"%v", "%+v", "%#v"} {
		if text := fmt.Sprintf(format, got); strings.Contains(text, "fake-") {
			t.Errorf("%s prints a token: %s", format, text)
		}
	}
	text, err := json.Marshal(got)
	if err != nil || strings.Contains(string(text), "fake-") || !strings.Contains(string(text), `"Token":"(set)"`) {
		t.Errorf("Marshal() = %s, %v, want the tokens as (set)", text, err)
	}
	var log strings.Builder
	slog.New(slog.NewJSONHandler(&log, nil)).Info("x", "token", got.GitHub.Token, "settings", got)
	if strings.Contains(log.String(), "fake-") {
		t.Errorf("the log has a token: %s", log.String())
	}
}
