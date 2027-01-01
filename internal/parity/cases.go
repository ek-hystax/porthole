package parity

import (
	"slices"
	"strings"
)

// Case is one command line to compare. Both tools get the same Args.
type Case struct {
	Args []string
	// Text says that the output is text for a reader and not a JSON document.
	Text bool
	// Allowed are the differences that the output may have.
	Allowed []Allowance
}

func (c Case) String() string { return strings.Join(c.Args, " ") }

// Allowance is a difference that is no fault of Porthole, for now or for good.
type Allowance struct {
	Name string
	// Until is the ticket that removes the allowance, or "" when it stays.
	Until  string
	Reason string
	// OnlyAfter is what gh-pr-tools has to say on stderr for the difference to be allowed, or
	// "" when it says nothing about it. Check looks at this, and CompareJSON and CompareText
	// do not.
	OnlyAfter string
	// Skip takes the difference out of both documents. It returns where the
	// difference was, such as "#7", and nothing when it was not there. It must
	// leave every other difference in.
	Skip func(oldDoc, newDoc map[string]any) []string
	// SkipText is Skip for a case with Text. It gets both texts without codes and
	// returns the old one without the difference.
	SkipText func(oldText, newText string) (text string, where []string)
}

// lostThreads is about many PRs at once. gh-pr-tools gives all of them to jq as one argument,
// and when that is too long for the system, its document has no threads at all. The document
// is the same when its request for the threads fails, but that is no reason to allow anything.
var lostThreads = Allowance{
	Name:      "threads that gh-pr-tools has lost",
	Reason:    `It prints "Argument list too long" for so many PRs, and null for the threads of each`,
	OnlyAfter: "Argument list too long",
	Skip: func(oldDoc, newDoc map[string]any) []string {
		for _, pr := range prs(oldDoc) {
			if threads, ok := pr["threads"]; !ok || threads != nil {
				return nil
			}
		}
		var where []string
		for _, pr := range prs(newDoc) {
			if pr["threads"] != nil {
				where = append(where, prName(pr))
			}
		}
		if len(where) == 0 {
			return nil
		}
		for _, pr := range slices.Concat(prs(oldDoc), prs(newDoc)) {
			delete(pr, "threads")
			delete(pr, "threadsTruncated")
		}
		return where
	},
}

// Cases are the commands that are compared. A ported command adds its own here,
// one for each set of flags that changes the output. Those of prd are in PrdCases.
var Cases = []Case{
	{Args: []string{"todo", "--json"}},
	{Args: []string{"todo", "--json", "--include-drafts"}},
	{Args: []string{"todo"}, Text: true},
	{Args: []string{"todo", "--long"}, Text: true},
	{Args: []string{"todo", "--short-links", "--short-labels"}, Text: true},
	{Args: []string{"mine", "--json"}},
	{Args: []string{"mine", "--json", "--include-assigned", "--include-drafts"}},
	{Args: []string{"mine"}, Text: true},
	{Args: []string{"mine", "--long"}, Text: true},
	{Args: []string{"mine", "--include-assigned", "--include-drafts", "--short-links", "--short-labels"}, Text: true},
	{Args: []string{"track", "--json"}, Allowed: []Allowance{lostThreads}},
	{Args: []string{"track", "--json", "--limit", "20"}},
	{Args: []string{"track"}, Text: true},
	{Args: []string{"track", "--long", "--limit", "5", "--short-links", "--short-labels"}, Text: true},
	{Args: []string{"stale-branches"}, Text: true},
	{Args: []string{"stale-branches", "--limit", "5"}, Text: true},
	{Args: []string{"stale-branches", "--all"}, Text: true},
}

// NamedCases are the cases for PRs and tickets that are named. They belong to one repo, so the
// user gives them, as arguments of track with a space between them. Without any there are no
// cases.
func NamedCases(arguments string) []Case {
	named := strings.Fields(arguments)
	if len(named) == 0 {
		return nil
	}
	return []Case{
		{Args: append([]string{"track", "--json"}, named...), Allowed: []Allowance{lostThreads}},
		{Args: append([]string{"track", "--long"}, named...), Text: true},
	}
}
