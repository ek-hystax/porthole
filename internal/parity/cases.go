package parity

import "strings"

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
	// Skip takes the difference out of both documents. It returns where the
	// difference was, such as "#7", and nothing when it was not there. It must
	// leave every other difference in.
	Skip func(oldDoc, newDoc map[string]any) []string
	// SkipText is Skip for a case with Text. It gets both texts without codes and
	// returns the old one without the difference.
	SkipText func(oldText, newText string) (text string, where []string)
}

// Cases are the commands that are compared. A ported command adds its own here,
// one for each set of flags that changes the output.
var Cases = []Case{
	{Args: []string{"todo", "--json"}},
	{Args: []string{"todo", "--json", "--include-drafts"}},
	{Args: []string{"todo"}, Text: true, Allowed: []Allowance{jiraColumns}},
	{Args: []string{"todo", "--long"}, Text: true, Allowed: []Allowance{jiraColumns}},
	{Args: []string{"todo", "--short-links", "--short-labels"}, Text: true, Allowed: []Allowance{jiraColumns}},
}

// The old table always has these two columns, also when no Jira site is set.
var jiraColumns = Allowance{
	Name:     "Jira columns",
	Until:    "ticket 10",
	Reason:   "Porthole does not show tickets yet",
	SkipText: WithoutJiraColumns,
}
