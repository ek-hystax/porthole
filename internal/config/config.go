// Package config finds, reads and checks the config file, and turns it into the
// settings of one profile.
package config

import (
	"cmp"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Defaults for settings the file does not have.
const (
	defaultApprovalThreshold = 1
	defaultWatchInterval     = 5 * time.Minute
	defaultTeamCache         = time.Hour
)

// MinWatchInterval is the shortest interval of a watch. Every refresh sends several
// requests, and GitHub gives an account a limited number of them each hour.
const MinWatchInterval = 10 * time.Second

// File is a config file that passed every check. Its values are private, so
// that commands use the resolved Settings.
type File struct {
	github          *GitHub
	jira            *Jira
	preferences     preferences
	telegramHandles map[string]string
	profiles        map[string]profile
}

// GitHub is a github block: a token, or the gh account to ask for one.
type GitHub struct {
	Token Token
	User  string
}

// Jira is a jira block.
type Jira struct {
	Site  string
	Email string
	Token Token
}

// preferences holds a nil for a value the file does not have, because false and
// 0 are values too.
type preferences struct {
	includeDrafts, shortLinks, shortLabels *bool
	watchInterval, teamCache               *time.Duration
}

type profile struct {
	repo              string
	org               string
	username          string
	jiraPrefix        string
	approvalThreshold *int
	threadWatchUsers  []string
	track             []string
	github            *GitHub
	jira              *Jira
}

// Token is a secret. It prints as "(set)" or "(not set)". Convert it to a
// string to use it.
type Token string

func (t Token) String() string {
	if t == "" {
		return "(not set)"
	}
	return "(set)"
}

// GoString keeps the token out of %#v.
func (t Token) GoString() string { return t.String() }

// MarshalText keeps the token out of JSON and YAML, also when it is a field of a
// larger value.
func (t Token) MarshalText() ([]byte, error) { return []byte(t.String()), nil }

// LogValue keeps the token out of a log entry that has it as an attribute. In a
// larger value, String and MarshalText do that.
func (t Token) LogValue() slog.Value { return slog.StringValue(t.String()) }

// Load reads and checks the file at path. The error is an *InvalidError when
// the file has problems, ErrEmpty when it holds nothing, and matches
// fs.ErrNotExist when there is no file.
func Load(path string) (*File, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read the config file: %w", err)
	}
	file, problems, err := parse(data)
	if err != nil {
		return nil, err
	}
	if len(problems) > 0 {
		return nil, &InvalidError{path: path, problems: problems}
	}
	return file, nil
}

// InvalidError lists every problem in a config file. It holds no values from
// the file, because any of them may be a token.
type InvalidError struct {
	path     string
	problems []problem
}

type problem struct {
	line int // 0 when unknown
	text string
}

func (e *InvalidError) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "cannot use the config file %s", e.path)
	name := filepath.Base(e.path)
	for _, p := range e.problems {
		if p.line == 0 {
			fmt.Fprintf(&b, "\n%s: %s", name, p.text)
			continue
		}
		fmt.Fprintf(&b, "\n%s:%d: %s", name, p.line, p.text)
	}
	return b.String()
}

// Profiles returns the names of all profiles in alphabetical order.
func (f *File) Profiles() []string {
	return slices.Sorted(maps.Keys(f.profiles))
}

// ProfilesFor returns the names of the profiles for a GitHub repo, given as
// owner/name. GitHub ignores case in both, and so does this.
func (f *File) ProfilesFor(repo string) []string {
	var names []string
	for _, name := range f.Profiles() {
		if strings.EqualFold(f.profiles[name].repo, repo) {
			names = append(names, name)
		}
	}
	return names
}

// Profile returns the profile with this name.
func (f *File) Profile(name string) (Profile, error) {
	if _, ok := f.profiles[name]; !ok {
		return Profile{}, fmt.Errorf("no profile is named %q. Profiles in the config file: %s",
			name, cmp.Or(strings.Join(f.Profiles(), ", "), "none"))
	}
	return Profile{Name: name, file: f}, nil
}

// Profile is one profile of a File.
type Profile struct {
	Name string
	file *File
}

// Flags holds the settings given on the command line. A nil field means the
// flag was not given, which is not the same as false.
type Flags struct {
	IncludeDrafts *bool
	ShortLinks    *bool
	ShortLabels   *bool
	WatchInterval *time.Duration
}

// TokenSource says where a token came from.
type TokenSource string

// The sources in the order they are tried. This package reads the first three. The last
// one is for GitHub only.
const (
	TokenFromEnvironment TokenSource = "environment"
	TokenFromProfile     TokenSource = "profile"
	TokenFromConfig      TokenSource = "config" // the top-level github or jira block
	TokenFromGH          TokenSource = "gh"
)

// Settings is what a command works with: every setting of one profile, after
// flags, environment, profile, top level and defaults are applied.
type Settings struct {
	Profile           string
	Repo              string // owner/name
	Org               string
	Username          string // empty when it has to come from the token
	JiraPrefix        string
	ApprovalThreshold int
	ThreadWatchUsers  []string
	Track             []string

	GitHub            GitHub
	GitHubTokenSource TokenSource // empty when gh has to supply the token
	// GitHubOwnBlock says that the profile has a "github" block of its own, so
	// the top-level one was not looked at.
	GitHubOwnBlock bool
	Jira           Jira
	// JiraTokenSource is empty when there is no token for Jira.
	JiraTokenSource TokenSource

	IncludeDrafts bool
	ShortLinks    bool
	ShortLabels   bool
	WatchInterval time.Duration
	TeamCache     time.Duration // 0 turns the cache off

	TelegramHandles map[string]string // by GitHub login
}

// Settings resolves the profile. For each setting the first of these wins:
// flag, environment, profile, top level, default. The result shares no data with
// the File.
func (p Profile) Settings(flags Flags, getenv func(string) string) Settings {
	raw, prefs := p.file.profiles[p.Name], p.file.preferences
	owner, _, _ := strings.Cut(raw.repo, "/")

	// A profile's block replaces the top-level one whole. Mixing the two could
	// pair one account's email with another's token.
	github, source := firstSet(GitHub{}, raw.github, p.file.github), TokenFromConfig
	if raw.github != nil {
		source = TokenFromProfile
	}
	if token := cmp.Or(getenv("GH_TOKEN"), getenv("GITHUB_TOKEN")); token != "" {
		github, source = GitHub{Token: Token(token)}, TokenFromEnvironment
	}
	if github.Token == "" {
		source = ""
	}
	jira, jiraSource := firstSet(Jira{}, raw.jira, p.file.jira), TokenFromConfig
	if raw.jira != nil {
		jiraSource = TokenFromProfile
	}
	if token := getenv("JIRA_API_TOKEN"); token != "" {
		jira.Token, jiraSource = Token(token), TokenFromEnvironment
	}
	if jira.Token == "" {
		jiraSource = ""
	}

	return Settings{
		Profile:           p.Name,
		Repo:              raw.repo,
		Org:               cmp.Or(raw.org, owner),
		Username:          raw.username,
		JiraPrefix:        raw.jiraPrefix,
		ApprovalThreshold: firstSet(defaultApprovalThreshold, raw.approvalThreshold),
		ThreadWatchUsers:  slices.Clone(raw.threadWatchUsers),
		Track:             slices.Clone(raw.track),
		GitHub:            github,
		GitHubTokenSource: source,
		GitHubOwnBlock:    raw.github != nil,
		Jira:              jira,
		JiraTokenSource:   jiraSource,
		IncludeDrafts:     firstSet(false, flags.IncludeDrafts, prefs.includeDrafts),
		ShortLinks:        firstSet(false, flags.ShortLinks, prefs.shortLinks),
		ShortLabels:       firstSet(false, flags.ShortLabels, prefs.shortLabels),
		WatchInterval:     firstSet(defaultWatchInterval, flags.WatchInterval, prefs.watchInterval),
		TeamCache:         firstSet(defaultTeamCache, prefs.teamCache),
		TelegramHandles:   maps.Clone(p.file.telegramHandles),
	}
}

// firstSet returns the first candidate that is not nil. cmp.Or would skip a
// false or a 0 that someone set on purpose.
func firstSet[T any](fallback T, candidates ...*T) T {
	for _, c := range candidates {
		if c != nil {
			return *c
		}
	}
	return fallback
}
