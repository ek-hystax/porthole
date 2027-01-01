package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/spf13/pflag"

	"github.com/ek-hystax/porthole/internal/config"
)

// This file reads what "track" is asked to follow: its arguments and its lists.

// trackRef is a PR or a ticket that the user has named. One of the two fields is empty.
type trackRef struct {
	number int
	ticket string // the key in upper case
}

// numberPattern matches what somebody means as the number of a PR, or as a link to one, also
// when GitHub cannot have such a number.
var numberPattern = regexp.MustCompile(`(?i)^(?:#|(?:https?://)?(?:www\.)?github\.com/[^/]+/[^/]+/pull/)?[+-]?[0-9]+(?:[/?#].*)?$`)

// parseTrackRef reads a PR number, a ticket key, or a link to one of them. What it returns is
// safe in a query of GitHub. The profile reads its "track" list by the same rules.
func parseTrackRef(text string, s config.Settings) (trackRef, error) {
	entry, ok := config.TrackEntry(text)
	switch {
	case !ok && numberPattern.MatchString(text):
		return trackRef{}, fmt.Errorf("%q has no valid PR number, which is from 1 to 2147483647 and has no zeros in front", text)
	case !ok:
		return trackRef{}, fmt.Errorf("%q is not a PR number, a PR link or a Jira ticket", text)
	}
	number := strings.TrimPrefix(entry, "#")
	if link, isLink := strings.CutPrefix(entry, "https://github.com/"); isLink {
		var repo string
		// Another repo can have a PR with the same number.
		if repo, number, _ = strings.Cut(link, "/pull/"); !strings.EqualFold(repo, s.Repo) {
			return trackRef{}, fmt.Errorf("%s is a PR of %s, and the repo of the profile is %s", entry, repo, s.Repo)
		}
	}
	if n, err := strconv.Atoi(number); err == nil {
		return trackRef{number: n}, nil
	}
	project, _, _ := strings.Cut(entry, "-")
	if s.JiraPrefix != "" && !strings.EqualFold(project, s.JiraPrefix) {
		return trackRef{}, fmt.Errorf("%s is no ticket of %s, which is the jira_prefix of the profile", entry, s.JiraPrefix)
	}
	return trackRef{ticket: strings.ToUpper(entry)}, nil
}

// trackLists is the value of --list, which can be given more than once.
type trackLists struct {
	flags *pflag.FlagSet
	given []trackList
}

type trackList struct {
	path string
	// at is how many arguments are before the flag. The PRs of the list go there, because the
	// order is that of the command line.
	at int
}

// Set is a part of pflag.Value. The flags are read from left to right, so the arguments until
// now are those before this one.
func (l *trackLists) Set(path string) error {
	if path == "" {
		return errors.New("it needs the path of a file")
	}
	l.given = append(l.given, trackList{path: path, at: l.flags.NArg()})
	return nil
}

func (l *trackLists) String() string {
	var paths []string
	for _, list := range l.given {
		paths = append(paths, list.path)
	}
	return strings.Join(paths, ", ")
}

// Type is a part of pflag.Value.
func (*trackLists) Type() string { return "file" }

// placeAmong returns the arguments with each flag in its place, for the header of a watch.
func (l *trackLists) placeAmong(args []string) []string {
	all, _ := l.insertInto(args, func(path string) ([]string, error) { return []string{"--list", path}, nil })
	return all
}

// insertInto returns the arguments with the entries of each list in its place.
func (l *trackLists) insertInto(args []string, read func(path string) ([]string, error)) ([]string, error) {
	var all []string
	done := 0
	for _, list := range l.given {
		entries, err := read(list.path)
		if err != nil {
			return nil, err
		}
		all = append(append(all, args[done:list.at]...), entries...)
		done = list.at
	}
	return append(all, args[done:]...), nil
}

// readTrackList returns the entries of a list file.
func (a *App) readTrackList(path string) ([]string, error) {
	file := path
	// As for the config file, see configPath.
	if !filepath.IsAbs(path) && filepath.VolumeName(path) == "" && !os.IsPathSeparator(path[0]) && a.Dir != "" {
		file = a.Dir + string(filepath.Separator) + path
	}
	text, err := os.ReadFile(file)
	if err != nil {
		// The error names the file too, which can have another path.
		if e, ok := errors.AsType[*os.PathError](err); ok {
			err = e.Err
		}
		return nil, fmt.Errorf("read the list %s: %w", path, err)
	}
	return trackListEntries(string(text)), nil
}

// commentPattern matches a comment at the end of a line. A # without a space before it can be a
// part of a link.
var commentPattern = regexp.MustCompile(`\s#.*`)

// trackListEntries returns the entries of a list, one for each line. A # starts a comment,
// unless a digit is after it at the start of a line, because "#12" is how people write a PR.
func trackListEntries(text string) []string {
	var entries []string
	// Some editors on Windows put a byte order mark at the start of a file.
	for line := range strings.Lines(strings.TrimPrefix(text, "\ufeff")) {
		line = strings.TrimSpace(line)
		if after, marked := strings.CutPrefix(line, "#"); marked && (after == "" || !onlyDigits(after[:1])) {
			continue
		}
		if line = strings.TrimSpace(commentPattern.ReplaceAllString(line, "")); line != "" {
			entries = append(entries, line)
		}
	}
	return entries
}

// trackLimit is the value of --limit.
type trackLimit int

var countPattern = regexp.MustCompile(`^[1-9][0-9]*$`)

// Set is a part of pflag.Value. The type for numbers in pflag takes "010" for 8.
func (l *trackLimit) Set(text string) error {
	n, err := strconv.Atoi(text)
	if err != nil || !countPattern.MatchString(text) {
		return errors.New("use a number from 1 on, without zeros in front")
	}
	*l = trackLimit(n)
	return nil
}

func (l *trackLimit) String() string { return strconv.Itoa(int(*l)) }

// Type is a part of pflag.Value.
func (*trackLimit) Type() string { return "int" }
