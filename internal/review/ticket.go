package review

import (
	"cmp"
	"regexp"
	"strings"
)

// Ticket is the ticket that a PR belongs to.
type Ticket struct {
	Key    string // such as "PROJ-12"
	URL    string // its page, or empty when it is not known
	Status string // in the words of the tracker, or empty when it is not known
}

// TicketPattern finds the keys of tickets in what people write.
type TicketPattern struct{ regexp *regexp.Regexp }

// NewTicketPattern returns the rule for the tickets of one project, whose keys start with
// the prefix. Without a prefix, any word with a hyphen and a number after it counts.
func NewTicketPattern(prefix string) TicketPattern {
	project := cmp.Or(regexp.QuoteMeta(prefix), "[A-Z]+")
	return TicketPattern{wordPattern(project + "-[0-9]+")}
}

// wordPattern finds what the pattern matches when it is a word of its own, in upper or lower
// case. An underscore is a part of a word. The word is the first group.
func wordPattern(pattern string) *regexp.Regexp {
	// \b knows only the letters of ASCII, and would find a key inside of a word in
	// another script.
	const wordPart = `\pL\pM\pN\p{Pc}`
	return regexp.MustCompile(`(?i)(?:^|[^` + wordPart + `])(` + pattern + `)(?:[^` + wordPart + `]|$)`)
}

// Find returns the first key in the first text that has one, or "". A key can be
// written in lower case, as branch names often are, and the result is in upper case. It
// has to be a word of its own. An underscore is a part of a word, so "PROJ-12_queue"
// has no key.
func (p TicketPattern) Find(texts ...string) string {
	for _, text := range texts {
		if found := p.regexp.FindStringSubmatch(text); found != nil {
			return strings.ToUpper(found[1])
		}
	}
	return ""
}
