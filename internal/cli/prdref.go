package cli

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/ek-hystax/porthole/internal/review"
)

// prRef is what an argument says about the PR that it is for. It has a number, or something
// to search for.
type prRef struct {
	number int
	// ticket is a key in upper case. A word in the form of a key can also be the name of a
	// branch, and then both are set.
	ticket, branch string
}

// parsePRRef reads the number of a PR, the key of a ticket, a link to one of them, or the
// name of a branch. repo and jiraPrefix are those of the profile.
func parsePRRef(arg, repo, jiraPrefix string) (prRef, error) {
	arg = strings.TrimSpace(arg)
	switch {
	case arg == "":
		return prRef{}, errors.New("the argument is empty. " + prRefForms)
	case isLink(arg):
		return parsePRLink(arg, repo, jiraPrefix)
	}
	// Porthole prints a PR as "#886".
	if digits := strings.TrimPrefix(arg, "#"); digits != "" && onlyDigits(digits) {
		return parsePRNumber(digits)
	}
	return prRef{ticket: wholeTicketKey(arg, jiraPrefix), branch: arg}, nil
}

const prRefForms = "Give the number of a PR, the key of a ticket, a link to one of them, or the name of a branch"

func parsePRNumber(digits string) (prRef, error) {
	// GitHub takes no number above 2147483647, the largest one of 32 bits with a sign.
	number, err := strconv.ParseInt(digits, 10, 32)
	if err != nil || number == 0 {
		return prRef{}, fmt.Errorf("%s is not the number of a PR", digits)
	}
	return prRef{number: int(number)}, nil
}

// wholeTicketKey returns the text in upper case when all of it is the key of a ticket, and
// else "".
func wholeTicketKey(text, jiraPrefix string) string {
	if key := review.NewTicketPattern(jiraPrefix).Find(text); strings.EqualFold(key, text) {
		return key
	}
	return ""
}

// isLink says whether an argument is a link. No branch has a colon in its name.
func isLink(arg string) bool {
	scheme, _, found := strings.Cut(arg, "://")
	return found && (strings.EqualFold(scheme, "https") || strings.EqualFold(scheme, "http"))
}

func parsePRLink(link, repo, jiraPrefix string) (prRef, error) {
	// What is after the "#" does not matter, and it can be text that Parse refuses.
	address, _, _ := strings.Cut(link, "#")
	u, err := url.Parse(address)
	if err != nil {
		return prRef{}, fmt.Errorf("%q is not a valid link", link)
	}
	path := strings.Split(strings.Trim(u.Path, "/"), "/")
	if host := strings.ToLower(u.Hostname()); host == "github.com" || host == "www.github.com" {
		// Such as yourorg/backend/pull/886/files.
		if len(path) < 4 || path[2] != "pull" || path[3] == "" || !onlyDigits(path[3]) {
			return prRef{}, fmt.Errorf("the link %q leads to no PR", link)
		}
		if linked := path[0] + "/" + path[1]; !strings.EqualFold(linked, repo) {
			return prRef{}, fmt.Errorf("the link is to a PR of %s, and the repo of the profile is %s. Pick another profile with --profile NAME", linked, repo)
		}
		return parsePRNumber(path[3])
	}
	// A page of a ticket ends with its key, and a board names the one that is open on it.
	for _, text := range []string{path[len(path)-1], u.Query().Get("selectedIssue")} {
		if key := wholeTicketKey(text, jiraPrefix); key != "" {
			return prRef{ticket: key}, nil
		}
	}
	ticket := "ticket"
	if jiraPrefix != "" {
		ticket += " that starts with " + jiraPrefix + "-"
	}
	return prRef{}, fmt.Errorf("the link %q leads to no PR, and to no %s", link, ticket)
}
