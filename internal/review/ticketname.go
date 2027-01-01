package review

import "regexp"

// NamesTicket says whether the text has the key of this ticket as a word of its own, in
// upper or lower case. It can have other keys too, while TicketPattern.Find only returns
// the first one.
func NamesTicket(text, key string) bool {
	const wordPart = `\pL\pM\pN\p{Pc}` // as in NewTicketPattern
	return regexp.MustCompile(`(?i)(?:^|[^` + wordPart + `])` + regexp.QuoteMeta(key) + `(?:[^` + wordPart + `]|$)`).MatchString(text)
}
