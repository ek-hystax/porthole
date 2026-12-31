package cli_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/ek-hystax/porthole/internal/cli"
	"github.com/ek-hystax/porthole/internal/github"
	"github.com/ek-hystax/porthole/internal/replay"
)

const twoProfiles = `
github: {token: fake-github-token}
jira: {site: https://yourorg.atlassian.net, email: you@example.com, token: fake-jira-token}
preferences: {include_drafts: true, watch_interval: 90m}
telegram_handles: {some-login: some_handle, a-login: a_handle}
profiles:
  backend:
    repo: yourorg/backend
    username: your-login
    jira_prefix: PROJ
    approval_threshold: 2
    thread_watch_users: [some-bot, a-lead]
    track: [PROJ-123, 4512]
  web:
    repo: yourorg/web
    github: {user: work-login}
    jira: {}
`

// machine is a fake computer: a home directory with a config file, and a
// current directory.
type machine struct {
	dir string
	env map[string]string
	// gh maps the accounts gh is logged in to to their tokens. The key "" is the
	// active account. A nil map means that gh is not installed.
	gh map[string]string
	// http answers requests. When it is nil, a request fails the test.
	http http.RoundTripper
	// now is the time on the clock. When it is zero, the clock is the real one, in UTC.
	now time.Time
	// terminal says what the streams are connected to. The zero value means pipes.
	terminal cli.Terminal
	// ctx stops the command when it is done. When it is nil, the end of the test
	// does.
	ctx context.Context
}

// newMachine writes config as the only config file. The current directory is
// not a git checkout, and the cache is an empty directory of the test.
func newMachine(t *testing.T, config string) *machine {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	writeFile(t, path, config)
	cache := t.TempDir()
	return &machine{dir: t.TempDir(), env: map[string]string{"PORTHOLE_CONFIG": path, "XDG_CACHE_HOME": cache, "LocalAppData": cache}}
}

// inCheckout moves to a new git checkout of a GitHub repo.
func (m *machine) inCheckout(t *testing.T, repo string) *machine {
	t.Helper()
	m.dir = t.TempDir()
	writeFile(t, filepath.Join(m.dir, ".git", "HEAD"), "ref: refs/heads/main\n")
	writeFile(t, filepath.Join(m.dir, ".git", "config"), "[remote \"origin\"]\n\turl = git@github.com:"+repo+".git\n")
	return m
}

// withRemote adds a remote to the current checkout.
func (m *machine) withRemote(t *testing.T, name, repo string) *machine {
	t.Helper()
	path := filepath.Join(m.dir, ".git", "config")
	text, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, string(text)+"[remote \""+name+"\"]\n\turl = git@github.com:"+repo+".git\n")
	return m
}

// withGhDefault does what "gh repo set-default" does for the last remote.
func (m *machine) withGhDefault(t *testing.T) *machine {
	t.Helper()
	path := filepath.Join(m.dir, ".git", "config")
	text, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, string(text)+"\tgh-resolved = base\n")
	return m
}

// inLinkedWorktree moves to a linked worktree of the current checkout.
func (m *machine) inLinkedWorktree(t *testing.T) *machine {
	t.Helper()
	admin := filepath.Join(m.dir, ".git", "worktrees", "feature")
	writeFile(t, filepath.Join(admin, "HEAD"), "ref: refs/heads/feature\n")
	writeFile(t, filepath.Join(admin, "commondir"), "../..\n")
	m.dir = t.TempDir()
	writeFile(t, filepath.Join(m.dir, ".git"), "gitdir: "+filepath.ToSlash(admin)+"\n")
	return m
}

func (m *machine) run(t *testing.T, args ...string) result {
	t.Helper()
	var stdout, stderr bytes.Buffer
	app := m.app(t, &stdout, &stderr)
	ctx := m.ctx
	if ctx == nil {
		ctx = t.Context()
	}
	code := app.Run(ctx, append([]string{"prt"}, args...))
	return result{code, stdout.String(), stderr.String()}
}

// app is the program on this machine. Signals never reach it.
func (m *machine) app(t *testing.T, stdout, stderr io.Writer) cli.App {
	t.Helper()
	transport := m.http
	if transport == nil {
		transport = replay.New(t, t.TempDir())
	}
	now := func() time.Time { return time.Now().UTC() }
	if !m.now.IsZero() {
		now = func() time.Time { return m.now }
	}
	return cli.App{
		Stdin:    strings.NewReader(""),
		Stdout:   stdout,
		Stderr:   stderr,
		Dir:      m.dir,
		Terminal: m.terminal,
		HTTP:     transport,
		Now:      now,
		Getenv:   func(name string) string { return m.env[name] },
		GHToken: func(_ context.Context, user string) (string, error) {
			if m.gh == nil {
				return "", github.ErrNoGH
			}
			if token := m.gh[user]; token != "" {
				return token, nil
			}
			return "", github.ErrNoGHLogin
		},
		StopOnSignal:  context.WithCancel,
		StdoutColumns: func() int { return 0 },
	}
}

func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func checkSuccess(t *testing.T, got result, stdout string) {
	t.Helper()
	if got.code != 0 || got.stderr != "" {
		t.Errorf("exit code = %d, stderr = %q, want 0 and no stderr", got.code, got.stderr)
	}
	if diff := cmp.Diff(stdout, got.stdout); diff != "" {
		t.Errorf("stdout (-want +got):\n%s", diff)
	}
}

// checkFailure checks that the command failed, printed nothing to stdout, and
// that stderr has each of the texts in want.
func checkFailure(t *testing.T, got result, want ...string) {
	t.Helper()
	if got.code != 1 || got.stdout != "" {
		t.Errorf("exit code = %d, stdout = %q, want 1 and no stdout", got.code, got.stdout)
	}
	for _, text := range want {
		if !strings.Contains(got.stderr, text) {
			t.Errorf("stderr = %q, want it to contain %q", got.stderr, text)
		}
	}
}

func TestProfileListMarksTheCurrentProfile(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		machine *machine
		args    []string
		want    string
	}{
		"outside a checkout": {
			newMachine(t, twoProfiles), nil, "backend\nweb\n",
		},
		"in a matching checkout": {
			newMachine(t, twoProfiles).inCheckout(t, "yourorg/web"), nil, "backend\nweb (current)\n",
		},
		"in a linked worktree of it": {
			newMachine(t, twoProfiles).inCheckout(t, "yourorg/web").inLinkedWorktree(t), nil, "backend\nweb (current)\n",
		},
		"in a checkout of another repo": {
			newMachine(t, twoProfiles).inCheckout(t, "yourorg/other"), nil, "backend\nweb\n",
		},
		"when only origin has a profile": {
			newMachine(t, twoProfiles).inCheckout(t, "yourorg/web").withRemote(t, "upstream", "other/web"), nil, "backend\nweb (current)\n",
		},
		"when upstream and origin have one": {
			newMachine(t, twoProfiles).inCheckout(t, "yourorg/web").withRemote(t, "upstream", "yourorg/backend"), nil, "backend (current)\nweb\n",
		},
		"when the gh default has no profile": {
			newMachine(t, twoProfiles).inCheckout(t, "me/web").withGhDefault(t).withRemote(t, "upstream", "yourorg/web"), nil, "backend\nweb (current)\n",
		},
		"with --profile": {
			newMachine(t, twoProfiles).inCheckout(t, "yourorg/web"), []string{"--profile", "backend"}, "backend (current)\nweb\n",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			checkSuccess(t, tt.machine.run(t, append([]string{"profile", "list"}, tt.args...)...), tt.want)
		})
	}
}

func TestProfileListWarnsWhenTwoProfilesHaveTheRepoOfTheCheckout(t *testing.T) {
	t.Parallel()
	m := newMachine(t, "profiles: {one: {repo: a/b}, two: {repo: a/b}}").inCheckout(t, "a/b")
	got := m.run(t, "profile", "list")
	if got.code != 0 || got.stdout != "one\ntwo\n" || !strings.Contains(got.stderr, "one, two") {
		t.Errorf("got %+v, want both profiles unmarked and a warning that names them", got)
	}
}

func TestProfileShowPrintsTheResolvedSettings(t *testing.T) {
	t.Parallel()
	const backend = `profile: backend
repo: yourorg/backend
org: yourorg
username: your-login
jira_prefix: PROJ
approval_threshold: 2
thread_watch_users: some-bot, a-lead
track: PROJ-123, 4512
github.login: your-login
github.token: (set)
github.token_source: config
github.user: (not set)
jira.site: https://yourorg.atlassian.net
jira.email: you@example.com
jira.token: (set)
preferences.include_drafts: true
preferences.short_links: false
preferences.short_labels: false
preferences.watch_interval: 1h30m
preferences.team_cache: 1h
telegram_handles: a-login=a_handle, some-login=some_handle
`
	const web = `profile: web
repo: yourorg/web
org: yourorg
username: (not set)
jira_prefix: (not set)
approval_threshold: 1
thread_watch_users: (not set)
track: (not set)
github.login: work-login
github.token: (set)
github.token_source: gh
github.user: work-login
jira.site: (not set)
jira.email: (not set)
jira.token: (not set)
preferences.include_drafts: true
preferences.short_links: false
preferences.short_labels: false
preferences.watch_interval: 1h30m
preferences.team_cache: 1h
telegram_handles: a-login=a_handle, some-login=some_handle
`
	// web has no username, so its login comes from GitHub.
	newWorkMachine := func() *machine {
		m := newMachine(t, twoProfiles)
		m.gh = map[string]string{"work-login": "fake-work-token"}
		m.http = answers{"fake-work-token": viewer("work-login")}
		return m
	}
	tests := map[string]struct {
		machine *machine
		args    []string
		want    string
	}{
		"by name":                    {newMachine(t, twoProfiles), []string{"backend"}, backend},
		"by --profile":               {newWorkMachine(), []string{"--profile", "web"}, web},
		"by -p":                      {newWorkMachine(), []string{"-p", "web"}, web},
		"in a matching checkout":     {newMachine(t, twoProfiles).inCheckout(t, "yourorg/backend"), nil, backend},
		"in a linked worktree of it": {newMachine(t, twoProfiles).inCheckout(t, "yourorg/backend").inLinkedWorktree(t), nil, backend},
		"--profile beats the checkout": {
			newWorkMachine().inCheckout(t, "yourorg/backend"), []string{"--profile", "web"}, web,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			checkSuccess(t, tt.machine.run(t, append([]string{"profile", "show"}, tt.args...)...), tt.want)
		})
	}
}

func TestErrorsSayHowToPickAProfile(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		machine *machine
		args    []string
		want    []string
	}{
		"outside a checkout": {
			newMachine(t, twoProfiles), nil,
			[]string{"prt: not inside a git checkout", "--profile NAME", "backend, web"},
		},
		"no profile for the checkout": {
			newMachine(t, twoProfiles).inCheckout(t, "yourorg/other"), nil,
			[]string{"yourorg/other", "--profile NAME", "backend, web"},
		},
		"no profile for any remote": {
			newMachine(t, twoProfiles).inCheckout(t, "me/other").withRemote(t, "upstream", "yourorg/other"), nil,
			[]string{"no profile has a repo of this checkout: yourorg/other, me/other", "--profile NAME"},
		},
		"no GitHub remote": {
			newMachine(t, twoProfiles).inCheckout(t, "not-a-repo"), nil,
			[]string{"no github.com remote in the .git/config", "--profile NAME", "backend, web"},
		},
		"two profiles for the checkout": {
			newMachine(t, "profiles: {one: {repo: a/b}, two: {repo: a/b}, three: {repo: a/c}}").inCheckout(t, "a/b"), nil,
			[]string{"a/b", "one, two", "--profile NAME"},
		},
		"unknown name": {
			newMachine(t, twoProfiles),
			[]string{"nope"},
			[]string{`"nope"`, "backend, web"},
		},
		"unknown --profile": {
			newMachine(t, twoProfiles).inCheckout(t, "yourorg/web"),
			[]string{"--profile", "nope"},
			[]string{`"nope"`, "backend, web"},
		},
		// An unset shell variable must not pick a profile silently.
		"empty --profile": {
			newMachine(t, twoProfiles).inCheckout(t, "yourorg/web"),
			[]string{"--profile", ""},
			[]string{"--profile needs a name", "backend, web"},
		},
		"a name and another --profile": {
			newMachine(t, twoProfiles),
			[]string{"web", "--profile", "backend"},
			[]string{"web", "backend"},
		},
		"no profiles in the file": {
			newMachine(t, "github: {token: fake-github-token}").inCheckout(t, "a/b"), nil,
			[]string{"no profiles", "prt init"},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			checkFailure(t, tt.machine.run(t, append([]string{"profile", "show"}, tt.args...)...), tt.want...)
		})
	}
}

func TestABrokenCheckoutStillSaysHowToPickAProfile(t *testing.T) {
	t.Parallel()
	m := newMachine(t, twoProfiles)
	writeFile(t, filepath.Join(m.dir, ".git"), "gitdir: gone\n")
	checkFailure(t, m.run(t, "profile", "show"), "git config of this checkout", "--profile NAME")

	got := m.run(t, "profile", "list")
	if got.code != 0 || got.stdout != "backend\nweb\n" || !strings.Contains(got.stderr, "prt: warning: ") {
		t.Errorf("got %+v, want the list and a warning", got)
	}
}

func TestConfigErrors(t *testing.T) {
	t.Parallel()
	for _, command := range []string{"list", "show"} {
		t.Run(command, func(t *testing.T) {
			t.Parallel()
			missing := newMachine(t, "")
			missing.env["PORTHOLE_CONFIG"] = filepath.Join(t.TempDir(), "gone.yaml")
			checkFailure(t, missing.run(t, "profile", command), "gone.yaml", "prt init")

			empty := newMachine(t, "# nothing yet\n")
			checkFailure(t, empty.run(t, "profile", command), "config.yaml", "is empty", "prt init")

			invalid := newMachine(t, "github: {tokn: fake-secret}\nprofiles: {backend: {repo: 5}}\n")
			got := invalid.run(t, "profile", command)
			checkFailure(t, got, "\nconfig.yaml:1: unknown key \"tokn\"", "\nconfig.yaml:2: \"repo\"")
			if strings.Contains(got.stderr, "fake-secret") {
				t.Errorf("stderr prints a value from the file: %q", got.stderr)
			}
		})
	}
}

func TestARelativeConfigPathStartsAtTheCurrentDirectory(t *testing.T) {
	t.Parallel()
	m := newMachine(t, "")
	writeFile(t, filepath.Join(m.dir, "here.yaml"), twoProfiles)
	m.env["PORTHOLE_CONFIG"] = "here.yaml"
	checkSuccess(t, m.run(t, "profile", "list"), "backend\nweb\n")
}

// The system follows link before "..", so the file is not in the current
// directory.
func TestARelativeConfigPathGoesThroughASymlink(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Windows removes .. before it follows a link")
	}
	m := newMachine(t, "")
	other := t.TempDir()
	writeFile(t, filepath.Join(other, "sub", "file"), "")
	writeFile(t, filepath.Join(other, "config.yaml"), twoProfiles)
	writeFile(t, filepath.Join(m.dir, "config.yaml"), "profiles: {wrong: {repo: a/b}}\n")
	if err := os.Symlink(filepath.Join(other, "sub"), filepath.Join(m.dir, "link")); err != nil {
		t.Fatal(err)
	}
	m.env["PORTHOLE_CONFIG"] = "link/../config.yaml"
	checkSuccess(t, m.run(t, "profile", "list"), "backend\nweb\n")
}

func TestTheChmodHintIsQuotedForAShell(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("there is no hint on Windows")
	}
	m := newMachine(t, "")
	path := filepath.Join(m.dir, "it's $HOME.yaml")
	writeFile(t, path, twoProfiles)
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	m.env["PORTHOLE_CONFIG"] = path
	want := "run: chmod 600 '" + m.dir + `/it'\''s $HOME.yaml'` + "\n"
	if got := m.run(t, "profile", "list"); !strings.HasSuffix(got.stderr, want) {
		t.Errorf("stderr = %q, want it to end with %q", got.stderr, want)
	}
}

func TestWarnsWhenOthersCanReadTheConfigFile(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("file modes do not say who can read a file on Windows")
	}
	const want = "prt: warning: other users on this machine can read "
	for name, config := range map[string]string{
		"a file that loads":     twoProfiles,
		"a file with a problem": "nope: 1\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newMachine(t, config)
			path := m.env["PORTHOLE_CONFIG"]
			if got := m.run(t, "profile", "list"); strings.Contains(got.stderr, "warning") {
				t.Errorf("stderr = %q for a file only its owner can read, want no warning", got.stderr)
			}
			if err := os.Chmod(path, 0o644); err != nil {
				t.Fatal(err)
			}
			got := m.run(t, "profile", "list")
			if !strings.HasPrefix(got.stderr, want) || !strings.Contains(got.stderr, path) {
				t.Errorf("stderr = %q, want a warning that starts with %q and names the file", got.stderr, want)
			}
		})
	}
}

func TestProfileRejectsAnUnknownSubcommand(t *testing.T) {
	t.Parallel()
	checkFailure(t, newMachine(t, twoProfiles).run(t, "profile", "nope"), `unknown command "nope" for "prt profile"`)
}
