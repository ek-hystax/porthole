// Package gitrepo finds the GitHub repos of a git checkout by reading its
// files. It does not run git.
package gitrepo

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

var (
	// ErrNotCheckout means the directory is not inside a git checkout.
	ErrNotCheckout = errors.New("not inside a git checkout")
	// ErrNoGitHubRemote means the config file of the checkout has no remote on
	// github.com. Git may know one from another file, which this package does not
	// read.
	ErrNoGitHubRemote = errors.New("found no github.com remote in the .git/config of this checkout")
)

// GitHubRepos returns the GitHub repos, as owner/name, of the checkout that
// holds dir, in the order gh prefers them: first the one chosen with "gh repo
// set-default", then one per remote. Without an error there is at least one.
func GitHubRepos(dir string) ([]string, error) {
	gitDir, err := findGitDir(dir)
	if err != nil {
		return nil, err
	}
	text, err := os.ReadFile(filepath.Join(gitDir, "config"))
	if err != nil {
		return nil, fmt.Errorf("read the git config of this checkout: %w", err)
	}
	return listRepos(parseRemotes(string(text)))
}

// findGitDir returns the directory that holds the git config for dir. For a
// linked worktree that is the .git directory of the main checkout.
func findGitDir(dir string) (string, error) {
	if dir == "" {
		return "", ErrNotCheckout
	}
	// Like git, look above the real directory and not above a symlink to it.
	if target, err := filepath.EvalSymlinks(dir); err == nil {
		dir = target
	}
	for {
		path := filepath.Join(dir, ".git")
		info, err := os.Stat(path)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			return "", fmt.Errorf("look for a git checkout: %w", err)
		case !info.IsDir():
			return followGitFile(path)
		case isFile(filepath.Join(path, "HEAD")):
			return path, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", ErrNotCheckout
		}
		dir = parent
	}
}

func isFile(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && !info.IsDir()
}

// followGitFile reads the .git file that a linked worktree or a submodule has
// in place of a directory.
func followGitFile(path string) (string, error) {
	text, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read the .git file of this checkout: %w", err)
	}
	target, ok := strings.CutPrefix(string(text), "gitdir:")
	if !ok {
		return "", fmt.Errorf("%s does not say where the git directory is", path)
	}
	gitDir := resolve(filepath.Dir(path), target)
	// Only a linked worktree has this file. It points at the main checkout.
	common, err := os.ReadFile(filepath.Join(gitDir, "commondir")) //nolint:gosec // following the path in a .git file is how git finds a worktree
	if errors.Is(err, fs.ErrNotExist) {
		return gitDir, nil
	}
	if err != nil {
		return "", fmt.Errorf("find the main checkout of this worktree: %w", err)
	}
	return resolve(gitDir, string(common)), nil
}

// resolve returns the path git wrote in a file, which may be relative to base
// and has forward slashes on Windows too.
func resolve(base, path string) string {
	path = filepath.FromSlash(strings.TrimSpace(path))
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(base, path)
}

type remote struct {
	name string
	url  string
	// resolved is what "gh repo set-default" stored: "base" for this remote's
	// own repo, or the owner/name of another one.
	resolved string
}

// repoPattern is owner/name. Checking it keeps the secret of a malformed URL out
// of messages.
var repoPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,39}/[A-Za-z0-9._-]{1,100}$`)

// listRepos follows the order of gh: the chosen repo, the remotes named upstream,
// github and origin, then the rest by name.
func listRepos(remotes []remote) ([]string, error) {
	rank := func(r remote) int {
		if i := slices.Index([]string{"upstream", "github", "origin"}, r.name); i >= 0 {
			return i
		}
		return 3
	}
	slices.SortFunc(remotes, func(a, b remote) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(a.name, b.name))
	})
	var chosen string
	var repos []string
	for _, r := range remotes {
		repo, ok := parseURL(r.url)
		if !ok {
			continue
		}
		repos = append(repos, repo)
		if r.resolved == "base" {
			chosen = cmp.Or(chosen, repo)
		} else if repoPattern.MatchString(r.resolved) {
			chosen = cmp.Or(chosen, r.resolved)
		}
	}
	if len(repos) == 0 {
		return nil, ErrNoGitHubRemote
	}
	if chosen != "" {
		repos = slices.Insert(repos, 0, chosen)
	}
	var unique []string
	for _, repo := range repos {
		if !slices.ContainsFunc(unique, func(other string) bool { return strings.EqualFold(other, repo) }) {
			unique = append(unique, repo)
		}
	}
	return unique, nil
}

// parseURL returns the owner/name in a remote URL, and false when the URL is
// not a repo on github.com.
func parseURL(raw string) (string, bool) {
	var host, path string
	var ssh bool
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil {
			return "", false
		}
		host, path, ssh = u.Hostname(), u.Path, strings.Contains(u.Scheme, "ssh")
	} else {
		// The short SSH form: [user@]host:path.
		var ok bool
		if host, path, ok = strings.Cut(raw, ":"); !ok || strings.ContainsAny(host, `/\`) {
			return "", false
		}
		host, ssh = host[strings.LastIndex(host, "@")+1:], true
	}
	host = strings.ToLower(host)
	if host != "github.com" && host != "www.github.com" && (!ssh || !isGitHubSSHHost(host)) {
		return "", false
	}
	path = strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	return path, repoPattern.MatchString(path)
}

// isGitHubSSHHost also accepts names that only the user's SSH config explains,
// such as work, github-work and github.com-work. People with two accounts define
// one per key. A name without a dot is taken for such an alias, unless it is one
// letter, which is a Windows drive, or names another service. An alias such as
// work may still stand for another host, but then the repo has to match a profile.
func isGitHubSSHHost(host string) bool {
	if host == "ssh.github.com" {
		return true
	}
	alias, isGitHub := strings.CutPrefix(host, "github.com-")
	if strings.Contains(alias, ".") {
		return false
	}
	return isGitHub || len(alias) > 1 && !strings.Contains(alias, "gitlab") && !strings.Contains(alias, "bitbucket")
}

var (
	sectionLine = regexp.MustCompile(`^\[\s*([A-Za-z0-9.-]+)(?:\s+"((?:[^"\\]|\\.)*)")?\s*\]`)
	keyLine     = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9-]*)\s*=\s*(.*)$`)
	escaped     = regexp.MustCompile(`\\(.)`)
)

// parseRemotes reads the remote sections of a git config file.
func parseRemotes(text string) []remote {
	// The line breaks at the end finish a last line that ends in a backslash.
	text = strings.ReplaceAll(text, "\r\n", "\n") + "\n\n"
	var remotes []remote
	current := -1    // index in remotes, -1 in any other section
	unfinished := "" // the start of a line that a backslash continues
	for line := range strings.Lines(text) {
		line = unfinished + strings.TrimSuffix(line, "\n")
		unfinished = ""
		if continues(line) {
			unfinished = strings.TrimSuffix(line, `\`)
			continue
		}
		line = strings.TrimSpace(line)
		if m := sectionLine.FindStringSubmatch(line); m != nil {
			current = -1
			// [remote.origin] is an old spelling of [remote "origin"]. Git still
			// reads it, and ignores case in it.
			section := strings.ToLower(m[1])
			if m[2] != "" {
				section += "." + escaped.ReplaceAllString(m[2], "$1")
			}
			if name, ok := strings.CutPrefix(section, "remote."); ok {
				current = slices.IndexFunc(remotes, func(r remote) bool { return r.name == name })
				if current < 0 {
					current = len(remotes)
					remotes = append(remotes, remote{name: name})
				}
			}
			line = strings.TrimSpace(line[len(m[0]):])
		}
		m := keyLine.FindStringSubmatch(line)
		if m == nil || current < 0 {
			continue
		}
		r := &remotes[current]
		switch strings.ToLower(m[1]) {
		case "url":
			r.url = cmp.Or(r.url, parseValue(m[2])) // git fetches from the first one
		case "gh-resolved":
			r.resolved = parseValue(m[2])
		}
	}
	return remotes
}

// continues reports whether a line goes on in the next one, which is when it ends
// in a backslash. A backslash after another one or in a comment does not count.
func continues(line string) bool {
	quoted := false
	for i := 0; i < len(line); i++ {
		switch c := line[i]; {
		case c == '"':
			quoted = !quoted
		case c == '\\':
			if i++; i == len(line) {
				return true
			}
		case !quoted && (c == '#' || c == ';'):
			return false
		}
	}
	return false
}

// parseValue removes quotes, escapes and a comment from a git config value.
func parseValue(raw string) string {
	var b strings.Builder
	quoted := false
	for i := 0; i < len(raw); i++ {
		switch c := raw[i]; {
		case c == '"':
			quoted = !quoted
		case c == '\\' && i+1 < len(raw):
			i++
			b.WriteByte(raw[i])
		case !quoted && (c == '#' || c == ';'):
			return strings.TrimSpace(b.String())
		default:
			b.WriteByte(c)
		}
	}
	return strings.TrimSpace(b.String())
}
