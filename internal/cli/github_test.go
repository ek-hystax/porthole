package cli_test

import (
	"fmt"
	"io"
	"maps"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ek-hystax/porthole/internal/replay"
)

// answers is a fake GitHub that knows a user by the token of the request.
type answers map[string]response

type response struct {
	status int
	scopes string
	body   string
}

func (a answers) RoundTrip(req *http.Request) (*http.Response, error) {
	defer req.Body.Close()
	if got := req.URL.String(); got != "https://api.github.com/graphql" {
		return nil, fmt.Errorf("unexpected request to %s", got)
	}
	r, ok := a[strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer ")]
	if !ok {
		r = response{http.StatusUnauthorized, "", `{"message": "Bad credentials"}`}
	}
	header := http.Header{}
	if r.scopes != "" {
		header.Set("X-OAuth-Scopes", r.scopes)
	}
	return &http.Response{StatusCode: r.status, Header: header, Request: req, Body: io.NopCloser(strings.NewReader(r.body))}, nil
}

// viewer is the answer to a query for the login that a token belongs to.
func viewer(login string) response {
	return response{http.StatusOK, "read:org, repo", fmt.Sprintf(`{"data": {"viewer": {"login": %q}}}`, login)}
}

// The profiles differ in where a token can come from. None has a username, so
// the login shows which token was sent to GitHub.
const everyTokenSource = `
github: {token: fake-config-token}
profiles:
  own-token: {repo: yourorg/one, github: {token: fake-profile-token}}
  own-account: {repo: yourorg/two, github: {user: work-login}}
  shared: {repo: yourorg/three}
  cleared: {repo: yourorg/four, github: {}}
`

func TestTokenLookupOrder(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		profile string
		env     map[string]string
		login   string
		source  string
	}{
		"GH_TOKEN beats GITHUB_TOKEN": {
			"own-token", map[string]string{"GH_TOKEN": "fake-env-token", "GITHUB_TOKEN": "fake-ci-token"}, "env-login", "environment",
		},
		"GITHUB_TOKEN beats the profile's token": {
			"own-token", map[string]string{"GITHUB_TOKEN": "fake-ci-token"}, "ci-login", "environment",
		},
		"the environment beats the profile's gh account": {
			"own-account", map[string]string{"GH_TOKEN": "fake-env-token"}, "env-login", "environment",
		},
		"the profile's token beats the top-level one": {"own-token", nil, "profile-login", "profile"},
		"the profile's gh account beats the top-level token": {
			"own-account", nil, "work-login", "gh",
		},
		"the top-level token beats gh": {"shared", nil, "config-login", "config"},
		"gh comes last":                {"cleared", nil, "active-login", "gh"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newMachine(t, everyTokenSource)
			maps.Copy(m.env, tt.env)
			m.gh = map[string]string{"": "fake-active-token", "work-login": "fake-work-token"}
			m.http = answers{
				"fake-env-token":     viewer("env-login"),
				"fake-ci-token":      viewer("ci-login"),
				"fake-profile-token": viewer("profile-login"),
				"fake-config-token":  viewer("config-login"),
				"fake-work-token":    viewer("work-login"),
				"fake-active-token":  viewer("active-login"),
			}
			got := m.run(t, "profile", "show", tt.profile)
			want := "github.login: " + tt.login + "\ngithub.token: (set)\ngithub.token_source: " + tt.source + "\n"
			if got.code != 0 || got.stderr != "" || !strings.Contains(got.stdout, want) {
				t.Errorf("got %+v, want success and %q", got, want)
			}
		})
	}
}

// A top-level user names a gh account for every profile without a block.
func TestTopLevelGHAccount(t *testing.T) {
	t.Parallel()
	m := newMachine(t, "github: {user: work-login}\nprofiles: {backend: {repo: yourorg/backend, username: your-login}}\n")
	m.gh = map[string]string{"": "fake-active-token", "work-login": "fake-work-token"}
	// The username is set, so there is no request.
	got := m.run(t, "profile", "show", "backend")
	want := "github.login: your-login\ngithub.token: (set)\ngithub.token_source: gh\ngithub.user: work-login\n"
	if got.code != 0 || !strings.Contains(got.stdout, want) {
		t.Errorf("got %+v, want success and %q", got, want)
	}
}

func TestGitHubErrors(t *testing.T) {
	t.Parallel()
	const (
		noToken = "profiles: {backend: {repo: yourorg/backend, username: your-login}}\n"
		account = "github: {user: work-login}\n" + noToken
		token   = "github: {token: fake-config-token}\nprofiles: {backend: {repo: yourorg/backend}}\n"
		// The empty block of the profile hides the token at the top.
		cleared   = "github: {token: fake-config-token}\nprofiles: {backend: {repo: yourorg/backend, github: {}}}\n"
		noOrgRead = "gist, repo"
		refresh   = `"gh auth refresh --hostname github.com --scopes repo,read:org"`
	)
	withScopes := func(scopes string) answers {
		r := viewer("your-login")
		r.scopes = scopes
		return answers{"fake-config-token": r, "fake-active-token": r, "fake-work-token": r}
	}
	tests := map[string]struct {
		config string
		gh     map[string]string
		http   answers
		want   []string
	}{
		"no token, no gh": {
			noToken, nil, nil,
			[]string{"prt: no GitHub token found", "GH_TOKEN and GITHUB_TOKEN", `"github" block of the config file`, "gh, which is not installed"},
		},
		"no token, gh without a login": {
			noToken,
			map[string]string{},
			nil,
			[]string{"no GitHub token found", "GH_TOKEN and GITHUB_TOKEN", `"github" block of the config file`, "gh, which is not logged in to github.com"},
		},
		"an account without gh": {
			account, nil, nil, []string{"work-login", "gh is not installed"},
		},
		"an account gh does not know": {
			account, map[string]string{"": "fake-active-token"}, nil, []string{"gh is not logged in to github.com as work-login"},
		},
		"a rejected token": {
			token, nil, answers{}, []string{`GitHub rejected the token from the top-level "github" block of the config file`},
		},
		"no token, and a block of the profile that hides the top-level one": {
			cleared, nil, nil,
			[]string{"no GitHub token found", `- "token" in the "github" block of the profile, which is used in place of the top-level block`},
		},
		"a token without read:org": {
			token, nil, withScopes(noOrgRead),
			[]string{
				`the token from the top-level "github" block of the config file`, "lacks the scope read:org",
				"Add what is missing to the token in the developer settings of GitHub",
			},
		},
		"a token of gh without read:org": {
			"profiles: {backend: {repo: yourorg/backend}}\n",
			map[string]string{"": "fake-active-token"},
			withScopes(noOrgRead),
			[]string{"the token from gh lacks the scope read:org", "Run " + refresh},
		},
		// gh refreshes the active account only.
		"a token of a gh account without read:org": {
			"github: {user: work-login}\nprofiles: {backend: {repo: yourorg/backend}}\n",
			map[string]string{"": "fake-active-token", "work-login": "fake-work-token"},
			withScopes(noOrgRead),
			[]string{`Run "gh auth switch --hostname github.com --user work-login", then ` + refresh},
		},
		"a token without repo": {
			token, nil, withScopes("public_repo, read:org"), []string{"lacks the scope repo"},
		},
		"a token without both": {
			token, nil, withScopes("gist"), []string{"lacks the scopes repo and read:org"},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newMachine(t, tt.config)
			m.gh = tt.gh
			if tt.http != nil {
				m.http = tt.http
			}
			got := m.run(t, "profile", "show", "backend")
			if got.code != 1 {
				t.Errorf("exit code = %d, want 1", got.code)
			}
			for _, text := range tt.want {
				if !strings.Contains(got.stderr, text) {
					t.Errorf("stderr = %q, want it to contain %q", got.stderr, text)
				}
			}
			// The settings help to find what is wrong, so they are printed anyway.
			if !strings.Contains(got.stdout, "repo: yourorg/backend\n") {
				t.Errorf("stdout = %q, want the settings", got.stdout)
			}
			if strings.Contains(got.stdout+got.stderr, "fake-") {
				t.Errorf("the output holds a token: %+v", got)
			}
		})
	}
}

// The recording comes from a real account. To make it again, see
// record_test.go.
func TestProfileShowWithARecordedAnswer(t *testing.T) {
	t.Parallel()
	m := newMachine(t, "github: {token: fake-config-token}\nprofiles: {backend: {repo: yourorg/backend}}\n")
	m.http = replay.New(t, filepath.Join("testdata", "recordings", "profile-show"))
	got := m.run(t, "profile", "show", "backend")
	if got.code != 0 || got.stderr != "" || !strings.Contains(got.stdout, "github.login: user-1\n") {
		t.Errorf("got %+v, want success and the login of the recording", got)
	}
}
