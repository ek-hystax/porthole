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
	// Allowed are the differences that a JSON document may have.
	Allowed []Allowance
}

func (c Case) String() string { return strings.Join(c.Args, " ") }

// Allowance is a difference that is no fault of Porthole, for now or for good.
type Allowance struct {
	Name string
	// Until is the ticket that removes the allowance, or "" when it stays.
	Until  string
	Reason string
	// Skip takes the difference out of both documents. It returns where the
	// difference was, such as "#7", and nothing when it was not there. It must
	// leave every other difference in.
	Skip func(oldDoc, newDoc map[string]any) []string
}

// Cases are the commands that are compared. A ported command adds its own here,
// one for each set of flags that changes the output.
var Cases = []Case{
	{Args: []string{"todo", "--json"}, Allowed: []Allowance{reviewThreads, teamRequests}},
	{Args: []string{"todo", "--json", "--include-drafts"}, Allowed: []Allowance{reviewThreads, teamRequests}},
}

var reviewThreads = Allowance{
	Name:   "review threads",
	Until:  "ticket 06",
	Reason: "Porthole does not look them up yet",
	Skip: func(oldDoc, newDoc map[string]any) []string {
		var skipped []string
		for _, pair := range prPairs(oldDoc, newDoc) {
			threads, ok := pair.new["threads"]
			notLookedUp := ok && threads == nil && pair.new["threadsTruncated"] == false
			if !notLookedUp || !has(pair.old, "threads") || !has(pair.old, "threadsTruncated") ||
				pair.old["threads"] == nil && pair.old["threadsTruncated"] == false {
				continue
			}
			for _, pr := range []map[string]any{pair.old, pair.new} {
				delete(pr, "threads")
				delete(pr, "threadsTruncated")
			}
			skipped = append(skipped, prName(pair.old))
		}
		return skipped
	},
}

var teamRequests = Allowance{
	Name:  "requests of a team",
	Until: "ticket 08",
	Reason: "Porthole finds only PRs that ask for you by name. The documents cannot tell the two apart, " +
		"so check that a team of yours is asked and you are not",
	Skip: func(oldDoc, newDoc map[string]any) []string {
		var skipped []string
		viewer, _ := oldDoc["viewer"].(string)
		inNew := prNames(newDoc)
		if list, ok := oldDoc["prs"].([]any); ok {
			oldDoc["prs"] = slices.DeleteFunc(list, func(item any) bool {
				pr, _ := item.(map[string]any)
				allowed := pr["requestedFromMe"] == true && !slices.Contains(inNew, prName(pr)) && notReviewedBy(pr, viewer)
				if allowed {
					skipped = append(skipped, prName(pr)+" (not in Porthole's list)")
				}
				return allowed
			})
		}
		for _, pair := range prPairs(oldDoc, newDoc) {
			if pair.old["requestedFromMe"] == true && pair.new["requestedFromMe"] == false {
				delete(pair.old, "requestedFromMe")
				delete(pair.new, "requestedFromMe")
				skipped = append(skipped, prName(pair.old)+" (requestedFromMe is false in Porthole)")
			}
		}
		return skipped
	},
}

// notReviewedBy is false when the PR has no list of reviews to look in.
func notReviewedBy(pr map[string]any, login string) bool {
	reviews, ok := pr["reviews"].([]any)
	return ok && !slices.ContainsFunc(reviews, func(item any) bool {
		review, _ := item.(map[string]any)
		author, _ := review["author"].(string)
		return strings.EqualFold(author, login)
	})
}

// prPair is one PR in both documents.
type prPair struct{ old, new map[string]any }

func prPairs(oldDoc, newDoc map[string]any) []prPair {
	var pairs []prPair
	newPRs, newNames := prs(newDoc), prNames(newDoc)
	for _, pr := range prs(oldDoc) {
		if i := slices.Index(newNames, prName(pr)); i >= 0 {
			pairs = append(pairs, prPair{pr, newPRs[i]})
		}
	}
	return pairs
}
