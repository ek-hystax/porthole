package review

import "regexp"

// TitleNamesTicket says whether the title has the key of this ticket as a word of its own, by
// the rule of TicketPattern. It can have other keys before it, while TicketPattern.Find only
// returns the first one.
//
// This is how gh-pr-tools finds the PR for "prd". For "track" it also looks at the branch, and
// takes a key with letters or an underscore after it. That rule is NamesTicket.
func (pr PR) TitleNamesTicket(key string) bool {
	return wordPattern(regexp.QuoteMeta(key)).MatchString(pr.Title)
}
