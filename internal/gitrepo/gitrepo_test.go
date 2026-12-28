package gitrepo_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ek-hystax/porthole/internal/gitrepo"
)

// write creates a file and the directories above it.
func write(t *testing.T, text string, path ...string) {
	t.Helper()
	file := filepath.Join(path...)
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// checkout creates a git checkout with this git config and returns its path.
func checkout(t *testing.T, config string) string {
	t.Helper()
	dir := t.TempDir()
	write(t, "ref: refs/heads/main\n", dir, ".git", "HEAD")
	write(t, config, dir, ".git", "config")
	return dir
}

// onlyRepo returns the GitHub repo of a checkout that should have just one.
func onlyRepo(dir string) (string, error) {
	repos, err := gitrepo.GitHubRepos(dir)
	return strings.Join(repos, ", "), err
}

func remote(name, url string) string {
	return "[remote \"" + name + "\"]\n\turl = " + url + "\n\tfetch = +refs/heads/*:refs/remotes/" + name + "/*\n"
}

func TestGitHubReposReadsTheRemoteURL(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		url  string
		want string // empty when the remote is not on GitHub
	}{
		"HTTPS":                           {"https://github.com/yourorg/backend.git", "yourorg/backend"},
		"HTTPS without .git":              {"https://github.com/yourorg/backend", "yourorg/backend"},
		"HTTPS with a slash at the end":   {"https://github.com/yourorg/backend/", "yourorg/backend"},
		"HTTPS with a login":              {"https://me:fake-secret@github.com/yourorg/backend.git", "yourorg/backend"},
		"HTTPS with www":                  {"https://www.github.com/yourorg/backend", "yourorg/backend"},
		"upper-case host":                 {"https://GitHub.com/yourorg/backend", "yourorg/backend"},
		"a dot in the name":               {"https://github.com/yourorg/back.end.git", "yourorg/back.end"},
		"SSH short form":                  {"git@github.com:yourorg/backend.git", "yourorg/backend"},
		"SSH short form without a user":   {"github.com:yourorg/backend.git", "yourorg/backend"},
		"SSH URL":                         {"ssh://git@github.com/yourorg/backend.git", "yourorg/backend"},
		"SSH over the HTTPS port":         {"ssh://git@ssh.github.com:443/yourorg/backend.git", "yourorg/backend"},
		"SSH alias for one account":       {"git@github.com-work:yourorg/backend.git", "yourorg/backend"},
		"SSH alias without GitHub's name": {"work:yourorg/backend.git", "yourorg/backend"},
		"a Windows path with slashes":     {"C:/git/backend.git", ""},
		"a relative path with a colon":    {"./work:yourorg/backend.git", ""},
		"short SSH alias":                 {"git@github-work:yourorg/backend.git", "yourorg/backend"},
		"SSH alias for GitLab":            {"git@gitlab:yourorg/backend.git", ""},
		"SSH alias for Bitbucket":         {"git@bitbucket-work:yourorg/backend.git", ""},
		"git protocol":                    {"git://github.com/yourorg/backend.git", "yourorg/backend"},
		"quoted value":                    {`"https://github.com/yourorg/backend.git" ; comment`, "yourorg/backend"},
		"another host":                    {"https://gitlab.com/yourorg/backend.git", ""},
		"another host over SSH":           {"git@gitlab.com:yourorg/backend.git", ""},
		"GitHub's name in another host":   {"git@github.example.com:yourorg/backend.git", ""},
		"HTTPS does not use SSH aliases":  {"https://github-work/yourorg/backend.git", ""},
		"a path on disk":                  {"/srv/git/github.com/backend.git", ""},
		"a Windows path on disk":          {`C:\\git\\backend.git`, ""},
		"HTTPS and SSH mixed up":          {"me:fake-secret@github.com:yourorg/backend", ""},
		"not a repo page":                 {"https://github.com/yourorg", ""},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := onlyRepo(checkout(t, remote("origin", tt.url)))
			if tt.want == "" {
				if !errors.Is(err, gitrepo.ErrNoGitHubRemote) {
					t.Errorf("GitHubRepos() = %q, %v, want ErrNoGitHubRemote", got, err)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Errorf("GitHubRepos() = %q, %v, want %q", got, err, tt.want)
			}
		})
	}
}

// gh prefers remotes in this order, and gh-pr-tools asks gh.
func TestGitHubReposFollowTheOrderOfGh(t *testing.T) {
	t.Parallel()
	const url = "https://github.com/"
	tests := map[string]struct {
		config string
		want   string
	}{
		"upstream before origin": {
			remote("origin", url+"me/backend") + remote("upstream", url+"yourorg/backend"), "yourorg/backend, me/backend",
		},
		"github before origin": {
			remote("origin", url+"me/backend") + remote("github", url+"yourorg/backend"), "yourorg/backend, me/backend",
		},
		"origin before other names": {
			remote("alice", url+"alice/backend") + remote("origin", url+"yourorg/backend"), "yourorg/backend, alice/backend",
		},
		"two remotes for one repo": {
			remote("origin", url+"yourorg/backend") + remote("ssh", "git@github.com:YourOrg/backend.git"), "yourorg/backend",
		},
		"other names in alphabetical order": {
			remote("zed", url+"zed/backend") + remote("alice", url+"alice/backend"), "alice/backend, zed/backend",
		},
		"a remote on another host is skipped": {
			remote("upstream", "https://gitlab.com/yourorg/backend") + remote("origin", url+"me/backend"), "me/backend",
		},
		"the remote chosen with gh repo set-default": {
			remote("origin", url+"me/backend") + "\tgh-resolved = base\n" + remote("upstream", url+"yourorg/backend"), "me/backend, yourorg/backend",
		},
		"the repo chosen with gh repo set-default": {
			remote("origin", url+"me/backend") + "\tgh-resolved = yourorg/backend\n", "yourorg/backend, me/backend",
		},
		"a chosen repo that is not owner/name": {
			remote("origin", url+"me/backend") + "\tgh-resolved = https://me:fake-secret@github.com/a/b\n", "me/backend",
		},
		"upstream before github": {
			remote("github", url+"me/backend") + remote("upstream", url+"yourorg/backend"), "yourorg/backend, me/backend",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := onlyRepo(checkout(t, tt.config))
			if err != nil || got != tt.want {
				t.Errorf("GitHubRepos() = %q, %v, want %q", got, err, tt.want)
			}
		})
	}
}

func TestGitHubReposReadsTheGitConfigFormat(t *testing.T) {
	t.Parallel()
	tests := map[string]string{
		"other sections":           "[core]\n\turl = https://github.com/no/no\n[branch \"main\"]\n\tremote = origin\n" + remote("origin", "https://github.com/yourorg/backend"),
		"comments":                 "# one\n; two\n[remote \"origin\"] # three\n\turl = https://github.com/yourorg/backend # four\n",
		"key on section line":      "[remote \"origin\"] url = https://github.com/yourorg/backend\n",
		"upper case":               "[REMOTE \"origin\"]\n\tURL=https://github.com/yourorg/backend\n",
		"Windows line endings":     strings.ReplaceAll(remote("origin", "https://github.com/yourorg/backend"), "\n", "\r\n"),
		"continued line":           "[remote \"origin\"]\n\turl = https://github.com/\\\nyourorg/backend\n",
		"comment with a backslash": "# C:\\git\\\n" + remote("origin", "https://github.com/yourorg/backend"),
		"comment after a value":    "[remote \"origin\"]\n\turl = https://github.com/yourorg/backend # C:\\\n\tprune = true\n",
		"comment before the URL":   "[remote \"origin\"]\n\tprune = true ; C:\\\n\turl = https://github.com/yourorg/backend\n",
		"escaped backslash":        "[remote \"origin\"]\n\tproxy = C:\\\\\n\turl = https://github.com/yourorg/backend\n",
		"backslash at the end":     "[remote \"origin\"]\n\turl = https://github.com/yourorg/backend\\",
		"section with a dot":       "[remote.origin]\n\turl = https://github.com/yourorg/backend\n",
		"first of two URLs":        "[remote \"origin\"]\n\turl = https://github.com/yourorg/backend\n\turl = https://github.com/no/no\n",
		"split section":            "[remote \"origin\"]\n\tprune\n[core]\n\tbare = false\n[remote \"origin\"]\n\turl = https://github.com/yourorg/backend\n",
	}
	for name, config := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := onlyRepo(checkout(t, config))
			if err != nil || got != "yourorg/backend" {
				t.Errorf("GitHubRepos() = %q, %v, want yourorg/backend", got, err)
			}
		})
	}
}

func TestGitHubReposFindsTheCheckout(t *testing.T) {
	t.Parallel()
	config := remote("origin", "https://github.com/yourorg/backend")

	check := func(t *testing.T, dir string) {
		t.Helper()
		got, err := onlyRepo(dir)
		if err != nil || got != "yourorg/backend" {
			t.Errorf("GitHubRepos() = %q, %v, want yourorg/backend", got, err)
		}
	}

	t.Run("from a directory below its root", func(t *testing.T) {
		t.Parallel()
		root := checkout(t, config)
		write(t, "", root, "a", "b", "file")
		check(t, filepath.Join(root, "a", "b"))
	})

	t.Run("through a symlink into it", func(t *testing.T) {
		t.Parallel()
		root := checkout(t, config)
		write(t, "", root, "a", "file")
		link := filepath.Join(t.TempDir(), "link")
		if err := os.Symlink(filepath.Join(root, "a"), link); err != nil {
			t.Skip("cannot create a symlink here:", err)
		}
		check(t, link)
	})

	t.Run("past a .git directory that is not a repo", func(t *testing.T) {
		t.Parallel()
		root := checkout(t, config)
		write(t, "", root, "a", ".git", "unrelated")
		check(t, filepath.Join(root, "a"))
	})

	t.Run("in a linked worktree", func(t *testing.T) {
		t.Parallel()
		root := checkout(t, config)
		admin := filepath.Join(root, ".git", "worktrees", "feature")
		write(t, "ref: refs/heads/feature\n", admin, "HEAD")
		write(t, "../..\n", admin, "commondir")
		tree := t.TempDir()
		write(t, "gitdir: "+filepath.ToSlash(admin)+"\n", tree, ".git")
		check(t, tree)
	})

	t.Run("in a linked worktree with a relative path", func(t *testing.T) {
		t.Parallel()
		root := checkout(t, config)
		admin := filepath.Join(root, ".git", "worktrees", "feature")
		write(t, "ref: refs/heads/feature\n", admin, "HEAD")
		write(t, "../..\n", admin, "commondir")
		write(t, "gitdir: ../.git/worktrees/feature\n", root, "feature", ".git")
		check(t, filepath.Join(root, "feature"))
	})

	t.Run("in a submodule", func(t *testing.T) {
		t.Parallel()
		root := checkout(t, remote("origin", "https://github.com/yourorg/parent"))
		write(t, "ref: refs/heads/main\n", root, ".git", "modules", "sub", "HEAD")
		write(t, config, root, ".git", "modules", "sub", "config")
		write(t, "gitdir: ../.git/modules/sub\n", root, "sub", ".git")
		check(t, filepath.Join(root, "sub"))
	})
}

func TestGitHubReposOutsideACheckout(t *testing.T) {
	t.Parallel()
	for name, dir := range map[string]string{
		"a plain directory":    t.TempDir(),
		"no current directory": "",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got, err := onlyRepo(dir); !errors.Is(err, gitrepo.ErrNotCheckout) {
				t.Errorf("GitHubRepos() = %q, %v, want ErrNotCheckout", got, err)
			}
		})
	}
}

func TestGitHubReposReportsABrokenWorktree(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write(t, "gitdir: "+filepath.ToSlash(filepath.Join(dir, "gone"))+"\n", dir, ".git")
	got, err := onlyRepo(dir)
	if err == nil || errors.Is(err, gitrepo.ErrNotCheckout) || errors.Is(err, gitrepo.ErrNoGitHubRemote) {
		t.Errorf("GitHubRepos() = %q, %v, want an error about the broken checkout", got, err)
	}
}
