package review

import (
	"slices"
	"strings"
	"time"
)

// Threads are the review threads of a PR.
type Threads struct {
	List []Thread // in the order the code host lists them
	More bool     // the PR has more threads than are in List
}

// Thread is a conversation about a part of a PR.
type Thread struct {
	ID       string
	Path     string // the file it is about
	Resolved bool
	// Opener wrote the first comment. It is a login, or empty when the account or
	// every comment is deleted.
	Opener   string
	Comments int
	// Last is the newest comment. It is nil when every comment is deleted, or when
	// the code host could not give it.
	Last *Comment
}

// Comment is one comment of a thread.
type Comment struct {
	Author    string // a login, or empty when the account is deleted
	URL       string
	CreatedAt time.Time
	Text      string // without markup
}

// OpenedBy says whether this person started the thread.
func (t Thread) OpenedBy(login string) bool {
	return login != "" && t.Opener == login
}

// excerptLength is how many characters of a comment an excerpt has.
const excerptLength = 200

// Excerpt returns the start of a comment on one line.
func (c Comment) Excerpt() string {
	text := strings.Join(strings.Fields(c.Text), " ")
	if characters := []rune(text); len(characters) > excerptLength {
		return strings.TrimSuffix(string(characters[:excerptLength]), " ") + "…"
	}
	return text
}

// ThreadState says who a thread waits for.
type ThreadState string

// The states of a thread.
const (
	ThreadPending  ThreadState = "pending"  // open, and the last word is not an answer of an owner
	ThreadAnswered ThreadState = "answered" // an owner wrote the last comment
	ThreadResolved ThreadState = "resolved"
)

// ThreadState returns the state of a thread of this PR for the user me. A thread
// needs a second comment to be answered, or one that an owner opened would be
// answered at once.
func (pr PR) ThreadState(t Thread, me string) ThreadState {
	switch {
	case t.Resolved:
		return ThreadResolved
	case t.Comments > 1 && t.Last != nil && pr.isOwner(t.Last.Author, me):
		return ThreadAnswered
	}
	return ThreadPending
}

// isOwner says whether the PR waits for this person's replies. That is its
// author, and also the user me when it is assigned to them. An app is never an
// owner, as in gh-pr-tools, which compares its login with "app/name". Nor is a
// deleted account, because nothing tells two of them apart.
func (pr PR) isOwner(login, me string) bool {
	if login == "" {
		return false
	}
	return login == pr.Author && !pr.ByApp || login == me && slices.Contains(pr.Assignees, me)
}

// WatchList holds the logins whose threads are counted apart. Its logins have no
// "[bot]" at the end, and none is there twice.
type WatchList []string

const botSuffix = "[bot]"

// NewWatchList makes a list from the logins of a profile and keeps their order.
// The login of a bot may end in "[bot]", as GitHub shows it on its pages. In the
// threads it comes without that.
func NewWatchList(logins []string) WatchList {
	var list WatchList
	for _, login := range logins {
		if start := len(login) - len(botSuffix); start > 0 && strings.EqualFold(login[start:], botSuffix) {
			login = login[:start]
		}
		if !list.Has(login) {
			list = append(list, login)
		}
	}
	return list
}

// Has says whether a login is in the list. Upper and lower case are the same.
func (w WatchList) Has(login string) bool { return w.index(login) >= 0 }

func (w WatchList) index(login string) int {
	return slices.IndexFunc(w, func(watched string) bool { return strings.EqualFold(watched, login) })
}

// ThreadCount is how many threads are in each state.
type ThreadCount struct{ Pending, Answered, Resolved int }

// Total is the number of threads in any state.
func (c ThreadCount) Total() int { return c.Pending + c.Answered + c.Resolved }

func (c *ThreadCount) add(state ThreadState) {
	switch state {
	case ThreadPending:
		c.Pending++
	case ThreadAnswered:
		c.Answered++
	case ThreadResolved:
		c.Resolved++
	}
}

// ThreadCounts are the threads of a PR by who opened them.
type ThreadCounts struct {
	// Mine are the threads of the user. Watching their own login takes none away.
	Mine ThreadCount
	// General are the threads of everyone who is not watched, the user included.
	General ThreadCount
	Watched []ThreadCount // one for each login of the watch list, in its order
}

// CountThreads counts the threads of the PR for the user me. When Threads.More is
// set, there may be more of each kind.
func (pr PR) CountThreads(me string, watched WatchList) ThreadCounts {
	counts := ThreadCounts{Watched: make([]ThreadCount, len(watched))}
	if pr.Threads == nil {
		return counts
	}
	for _, thread := range pr.Threads.List {
		state := pr.ThreadState(thread, me)
		if thread.OpenedBy(me) {
			counts.Mine.add(state)
		}
		if i := watched.index(thread.Opener); i >= 0 {
			counts.Watched[i].add(state)
		} else {
			counts.General.add(state)
		}
	}
	return counts
}
