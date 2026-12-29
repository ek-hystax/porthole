package parity_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/ek-hystax/porthole/internal/parity"
)

// todoCase is the case of "todo --json", with the differences it allows.
func todoCase(t *testing.T) parity.Case {
	t.Helper()
	i := slices.IndexFunc(parity.Cases, func(c parity.Case) bool { return c.String() == "todo --json" })
	if i < 0 {
		t.Fatal("there is no case for todo --json")
	}
	return parity.Cases[i]
}

// document is a document of todo for the user "me".
func document(prs ...string) string {
	return `{"viewer": "me", "prs": [` + strings.Join(prs, ", ") + `]}`
}

func TestDifferencesThatTodoAllows(t *testing.T) {
	t.Parallel()
	const kept = `{"number": 1, "requestedFromMe": true, "reviews": [], "threads": null, "threadsTruncated": false}`
	tests := map[string]struct {
		old, new string
		want     string // the whole report
	}{
		"nothing to skip": {document(kept), document(kept), "same"},
		"threads": {
			document(
				`{"number": 1, "threads": [{"id": "thread-1"}], "threadsTruncated": true}`,
				`{"number": 2, "threads": [], "threadsTruncated": false}`),
			document(
				`{"number": 1, "threads": null, "threadsTruncated": false}`,
				`{"number": 2, "threads": null, "threadsTruncated": false}`),
			"same, apart from what is allowed:\n" +
				"- review threads, until ticket 06. Porthole does not look them up yet: #1, #2",
		},
		"requests of a team": {
			document(kept,
				`{"number": 2, "requestedFromMe": true, "reviews": [{"author": "ann"}]}`,
				`{"number": 3, "requestedFromMe": true, "reviews": [{"author": "me"}]}`),
			document(kept, `{"number": 3, "requestedFromMe": false, "reviews": [{"author": "me"}]}`),
			"same, apart from what is allowed:\n" +
				"- requests of a team, until ticket 08. Porthole finds only PRs that ask for you by name. " +
				"The documents cannot tell the two apart, so check that a team of yours is asked and you are not: " +
				"#2 (not in Porthole's list), #3 (requestedFromMe is false in Porthole)",
		},
		"both": {
			document(`{"number": 2, "requestedFromMe": true, "reviews": []}`, `{"number": 3, "threads": [], "threadsTruncated": false}`),
			document(`{"number": 3, "threads": null, "threadsTruncated": false}`),
			"same, apart from what is allowed:\n" +
				"- review threads, until ticket 06. Porthole does not look them up yet: #3\n" +
				"- requests of a team, until ticket 08. Porthole finds only PRs that ask for you by name. " +
				"The documents cannot tell the two apart, so check that a team of yours is asked and you are not: " +
				"#2 (not in Porthole's list)",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := parity.CompareJSON(tt.old, tt.new, todoCase(t).Allowed...)
			if err != nil || !got.Same() || got.String() != tt.want {
				t.Errorf("got %v and the report\n%s\nwant\n%s", err, got, tt.want)
			}
		})
	}
}

func TestDifferencesThatTodoDoesNotAllow(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		old, new string
		want     string // a part of the report
	}{
		"a missing PR that I reviewed": {
			document(`{"number": 5, "requestedFromMe": true, "reviews": [{"author": "me"}]}`), document(), "#5",
		},
		// GitHub ignores the case of a login, and the profile may have another one.
		"a missing PR that I reviewed, with my login in another case": {
			document(`{"number": 5, "requestedFromMe": true, "reviews": [{"author": "Me"}]}`), document(), "#5",
		},
		"a missing PR that does not ask for me": {
			document(`{"number": 5, "requestedFromMe": false, "reviews": []}`), document(), "#5",
		},
		"a missing PR without a list of reviews": {
			document(`{"number": 5, "requestedFromMe": true}`), document(), "#5",
		},
		"a PR that only Porthole has": {
			document(), document(`{"number": 5, "requestedFromMe": true, "reviews": []}`), "#5",
		},
		"a request that only Porthole has": {
			document(`{"number": 5, "requestedFromMe": false}`), document(`{"number": 5, "requestedFromMe": true}`), "requestedFromMe",
		},
		"a request that Porthole does not mention": {
			document(`{"number": 5, "requestedFromMe": true}`), document(`{"number": 5}`), "requestedFromMe",
		},
		"threads that Porthole cut off": {
			document(`{"number": 5, "threads": [], "threadsTruncated": false}`),
			document(`{"number": 5, "threads": null, "threadsTruncated": true}`), "threadsTruncated",
		},
		"threads that the old document does not mention": {
			document(`{"number": 5, "threadsTruncated": true}`),
			document(`{"number": 5, "threads": null, "threadsTruncated": false}`), "threads",
		},
		"threadsTruncated that the old document does not mention": {
			document(`{"number": 5, "threads": []}`),
			document(`{"number": 5, "threads": null, "threadsTruncated": false}`), "threadsTruncated",
		},
		"another field of a PR with an allowed difference": {
			document(`{"number": 5, "requestedFromMe": true, "threads": [], "threadsTruncated": false, "title": "One"}`),
			document(`{"number": 5, "requestedFromMe": false, "threads": null, "threadsTruncated": false, "title": "Two"}`),
			"title",
		},
		"threads that Porthole has and gh-pr-tools has not": {
			document(`{"number": 5, "threads": null, "threadsTruncated": false}`),
			document(`{"number": 5, "threads": [], "threadsTruncated": false}`), "threads",
		},
		"threads that Porthole looked up": {
			document(`{"number": 5, "threads": [{"id": "thread-1"}], "threadsTruncated": false}`),
			document(`{"number": 5, "threads": [], "threadsTruncated": false}`), "thread-1",
		},
		"threads that Porthole does not mention": {
			document(`{"number": 5, "threads": [], "threadsTruncated": false}`), document(`{"number": 5}`), "threads",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := parity.CompareJSON(tt.old, tt.new, todoCase(t).Allowed...)
			if err != nil || got.Same() || !strings.Contains(got.String(), tt.want) {
				t.Errorf("got %v and the report\n%s\nwant a difference with %q", err, got, tt.want)
			}
		})
	}
}

func TestAnAllowanceForGoodNamesNoTicket(t *testing.T) {
	t.Parallel()
	title := parity.Allowance{
		Name: "titles", Reason: "gh changes them",
		Skip: func(oldDoc, newDoc map[string]any) []string {
			delete(oldDoc, "title")
			delete(newDoc, "title")
			return []string{"title"}
		},
	}
	got, err := parity.CompareJSON(`{"title": "One"}`, `{"title": "Two"}`, title)
	if want := "same, apart from what is allowed:\n- titles. gh changes them: title"; err != nil || got.String() != want {
		t.Errorf("got %v and the report %q, want %q", err, got, want)
	}
}

// A diff does not show what was skipped, so the report has both.
func TestADiffStillNamesWhatWasSkipped(t *testing.T) {
	t.Parallel()
	got, err := parity.CompareJSON(
		document(`{"number": 1, "threads": [], "threadsTruncated": false, "title": "One"}`),
		document(`{"number": 1, "threads": null, "threadsTruncated": false, "title": "Two"}`),
		todoCase(t).Allowed...)
	if err != nil || got.Same() || !strings.Contains(got.String(), "\nNot shown, because it is allowed:\n- review threads, until ticket 06.") {
		t.Errorf("got %v and the report\n%s", err, got)
	}
}
