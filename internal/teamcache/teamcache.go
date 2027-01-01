// Package teamcache keeps the teams of GitHub accounts in files, because they
// change rarely. It holds nothing about PRs.
package teamcache

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ek-hystax/porthole/internal/review"
)

// Dir returns the cache directory of Porthole on the given operating system, named
// as in runtime.GOOS. It may not exist. As for the config file, the XDG variable
// counts on macOS too.
func Dir(goos string, getenv func(string) string) (string, error) {
	if goos == "windows" {
		if dir := getenv("LocalAppData"); dir != "" {
			return filepath.Join(dir, "porthole"), nil
		}
		return "", errors.New("cannot tell where the cache is: LocalAppData is not set")
	}
	if dir := getenv("XDG_CACHE_HOME"); dir != "" {
		if !filepath.IsAbs(dir) {
			return "", errors.New("XDG_CACHE_HOME must be an absolute path")
		}
		return filepath.Join(dir, "porthole"), nil
	}
	home := getenv("HOME")
	switch {
	case home == "":
		return "", errors.New("cannot tell where the cache is: HOME is not set")
	case goos == "darwin":
		return filepath.Join(home, "Library", "Caches", "porthole"), nil
	}
	return filepath.Join(home, ".cache", "porthole"), nil
}

// Cache is a directory with one file for each account and organization, and one for each account
// and team whose review a PR has asked for.
type Cache struct {
	Dir      string
	Lifetime time.Duration    // how old an entry may be
	Now      func() time.Time // for Get
}

// format changes when an older Porthole could misread an entry, or a newer one an
// old entry.
const format = 1

type entry struct {
	Format int `json:"format"`
	// Org and Login say whose teams these are, so that a file with the wrong name
	// is not used.
	Org   string `json:"org"`
	Login string `json:"login"`
	// SavedAt is when the teams were looked up. It is in the file, because the time of a
	// file changes when it is copied.
	SavedAt   time.Time   `json:"savedAt"`
	Teams     []teamEntry `json:"teams"`
	MoreTeams bool        `json:"moreTeams"`
}

type teamEntry struct {
	Name    string   `json:"name"`
	Above   []string `json:"above"`
	Members []string `json:"members"`
	// MoreMembers says that Members is not the whole list.
	MoreMembers bool `json:"moreMembers"`
}

// Get returns the teams of an account in an organization, and when they were looked
// up. It returns nil when the cache does not have them or has them for too long. A
// file that cannot be used counts as none, and the next Put replaces it.
func (c Cache) Get(org, login string) (*review.Teams, time.Time) {
	data, err := os.ReadFile(c.path(org, login))
	if err != nil {
		return nil, time.Time{}
	}
	var e entry
	if json.Unmarshal(data, &e) != nil || e.Format != format || !strings.EqualFold(e.Org, org) || !strings.EqualFold(e.Login, login) {
		return nil, time.Time{}
	}
	// The age is negative when the clock was set back. How old the entry is cannot
	// be told then.
	if age := c.Now().Sub(e.SavedAt); age < 0 || age >= c.Lifetime {
		return nil, time.Time{}
	}
	teams := &review.Teams{More: e.MoreTeams}
	for _, t := range e.Teams {
		teams.List = append(teams.List, review.Team{Name: t.Name, Above: t.Above, Members: t.Members, MoreMembers: t.MoreMembers})
	}
	return teams, e.SavedAt
}

// Put stores the teams of an account in an organization, with the time when they were
// looked up. Someone who only adds members to the teams of Get passes its time on, or
// the entry would live longer than its lifetime. Teams that are too old by now are not
// stored. Nobody could use them, and another run may have stored newer ones since.
func (c Cache) Put(org, login string, teams *review.Teams, at time.Time) error {
	if c.Now().Sub(at) >= c.Lifetime {
		return nil
	}
	e := entry{Format: format, Org: org, Login: login, SavedAt: at.UTC(), MoreTeams: teams.More}
	for _, t := range teams.List {
		e.Teams = append(e.Teams, teamEntry{Name: t.Name, Above: t.Above, Members: t.Members, MoreMembers: t.MoreMembers})
	}
	data, err := json.Marshal(e)
	if err != nil {
		return fmt.Errorf("encode the teams: %w", err)
	}
	// Who is on a team is nobody else's business, so only the user can read it.
	if err := os.MkdirAll(c.Dir, 0o700); err != nil {
		return fmt.Errorf("make the cache directory: %w", err)
	}
	// Another run can read the file at the same time. It must not see half of it.
	file, err := os.CreateTemp(c.Dir, "new-*.json")
	if err != nil {
		return fmt.Errorf("write to the cache: %w", err)
	}
	_, err = file.Write(data)
	err = errors.Join(err, file.Close())
	if err == nil {
		err = os.Rename(file.Name(), c.path(org, login))
	}
	if err != nil {
		_ = os.Remove(file.Name())
		return fmt.Errorf("write to the cache: %w", err)
	}
	return nil
}

// path is the file for an account and an organization. GitHub ignores the case of
// both names. Neither has a dot in it, so two pairs never share a file. The first
// word keeps names such as "nul" apart from the devices of Windows.
func (c Cache) path(org, login string) string {
	name := "teams." + url.PathEscape(strings.ToLower(org)) + "." + url.PathEscape(strings.ToLower(login)) + ".json"
	return filepath.Join(c.Dir, name)
}
