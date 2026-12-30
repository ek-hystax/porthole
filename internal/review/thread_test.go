package review_test

import (
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/ek-hystax/porthole/internal/review"
)

func TestThreadState(t *testing.T) {
	t.Parallel()
	mine := func(comments int, last string) review.Thread {
		return review.Thread{Opener: "me", Comments: comments, Last: &review.Comment{Author: last}}
	}
	resolved := mine(2, "author")
	resolved.Resolved = true
	tests := map[string]struct {
		thread    review.Thread
		author    string
		assignees []string
		want      review.ThreadState
	}{
		"nobody replied":                     {mine(1, "me"), "author", nil, review.ThreadPending},
		"the author replied":                 {mine(2, "author"), "author", nil, review.ThreadAnswered},
		"the author replied and I came back": {mine(3, "me"), "author", nil, review.ThreadPending},
		"someone else replied":               {mine(2, "ann"), "author", nil, review.ThreadPending},
		"resolved after a reply":             {resolved, "author", nil, review.ThreadResolved},
		"opened by the author":               {mine(1, "me"), "me", nil, review.ThreadPending},
		"I replied on a PR assigned to me":   {mine(2, "me"), "author", []string{"ann", "me"}, review.ThreadAnswered},
		"another assignee replied":           {mine(2, "ann"), "author", []string{"ann", "me"}, review.ThreadPending},
		// Nothing says that it is the same account.
		"the author and the last comment are of deleted accounts": {mine(2, ""), "", nil, review.ThreadPending},
		"every comment is deleted":                                {review.Thread{}, "author", nil, review.ThreadPending},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			pr := review.PR{Author: tt.author, Assignees: tt.assignees}
			if got := pr.ThreadState(tt.thread, "me"); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

// gh-pr-tools compares the login of a reply with "app/some-app", which it never
// is. A person with the login of the app is no owner either.
func TestNoThreadOnAPRByAnAppIsAnsweredByTheApp(t *testing.T) {
	t.Parallel()
	thread := review.Thread{Opener: "me", Comments: 2, Last: &review.Comment{Author: "some-app"}}
	pr := review.PR{Author: "some-app", ByApp: true, Threads: &review.Threads{List: []review.Thread{thread}}}
	if got := pr.ThreadState(thread, "me"); got != review.ThreadPending {
		t.Errorf("state = %q, want %q", got, review.ThreadPending)
	}
	if got, want := pr.CountThreads("me", nil).Mine, (review.ThreadCount{Pending: 1}); got != want {
		t.Errorf("counts = %+v, want %+v", got, want)
	}
}

func TestWatchedThreadsLeaveTheGeneralCount(t *testing.T) {
	t.Parallel()
	by := func(login string) review.Thread {
		return review.Thread{Opener: login, Comments: 1, Last: &review.Comment{Author: login}}
	}
	pr := review.PR{Author: "author", Threads: &review.Threads{
		List: []review.Thread{by("some-bot"), by("me"), by("some-bot"), by("ann"), by("Lead")},
	}}
	watched := review.NewWatchList([]string{"Some-Bot[bot]", "lead", "some-bot"})
	if want := []string{"Some-Bot", "lead"}; !slices.Equal(watched, want) {
		t.Errorf("watch list = %q, want %q", watched, want)
	}
	want := review.ThreadCounts{
		Mine:    review.ThreadCount{Pending: 1},
		General: review.ThreadCount{Pending: 2},
		Watched: []review.ThreadCount{{Pending: 2}, {Pending: 1}},
	}
	if diff := cmp.Diff(want, pr.CountThreads("me", watched)); diff != "" {
		t.Errorf("counts (-want +got):\n%s", diff)
	}
}

func TestThreadsThatAreNotKnownCountAsNone(t *testing.T) {
	t.Parallel()
	want := review.ThreadCounts{Watched: []review.ThreadCount{{}}}
	if diff := cmp.Diff(want, review.PR{}.CountThreads("me", review.NewWatchList([]string{"some-bot"}))); diff != "" {
		t.Errorf("counts (-want +got):\n%s", diff)
	}
}

// A login is empty when the account is deleted.
func TestADeletedAccountIsNobody(t *testing.T) {
	t.Parallel()
	if (review.Thread{}).OpenedBy("") {
		t.Error("a thread of a deleted account is opened by the empty login")
	}
}
