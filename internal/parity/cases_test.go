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

func TestDifferencesThatTodoDoesNotAllow(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		old, new string
		want     string // a part of the report
	}{
		// As when Porthole does not find the requests of a team.
		"a missing PR that asks for me": {
			document(`{"number": 5, "requestedFromMe": true, "reviews": []}`), document(), "#5",
		},
		"a missing PR that I reviewed": {
			document(`{"number": 5, "requestedFromMe": false, "reviews": [{"author": "me"}]}`), document(), "#5",
		},
		"a PR that only Porthole has": {
			document(), document(`{"number": 5, "requestedFromMe": true, "reviews": []}`), "#5",
		},
		"a request that only Porthole has": {
			document(`{"number": 5, "requestedFromMe": false}`), document(`{"number": 5, "requestedFromMe": true}`), "requestedFromMe",
		},
		"a request that only gh-pr-tools has": {
			document(`{"number": 5, "requestedFromMe": true}`), document(`{"number": 5, "requestedFromMe": false}`), "requestedFromMe",
		},
		"a request that Porthole does not mention": {
			document(`{"number": 5, "requestedFromMe": true}`), document(`{"number": 5}`), "requestedFromMe",
		},
		"threads that only one tool has": {
			document(`{"number": 5, "threads": [], "threadsTruncated": false}`),
			document(`{"number": 5, "threads": null, "threadsTruncated": false}`), "threads",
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

// titles is an allowance for one field, at the top of the documents.
func titles(until string) parity.Allowance {
	return parity.Allowance{
		Name: "titles", Until: until, Reason: "gh changes them",
		Skip: func(oldDoc, newDoc map[string]any) []string {
			delete(oldDoc, "title")
			delete(newDoc, "title")
			return []string{"title"}
		},
	}
}

func TestTheReportNamesWhatWasSkipped(t *testing.T) {
	t.Parallel()
	tests := map[string]struct{ until, old, new, want string }{
		"until a ticket": {"ticket 99", `{"title": "One"}`, `{"title": "Two"}`, "same, apart from what is allowed:\n- titles, until ticket 99. gh changes them: title"},
		"for good":       {"", `{"title": "One"}`, `{"title": "Two"}`, "same, apart from what is allowed:\n- titles. gh changes them: title"},
		// A diff does not show what was skipped, so the report has both.
		"beside a diff": {"", `{"title": "One", "repo": "a"}`, `{"title": "Two", "repo": "b"}`, "\nNot shown, because it is allowed:\n- titles. gh changes them: title"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := parity.CompareJSON(tt.old, tt.new, titles(tt.until))
			if err != nil || !strings.HasSuffix(got.String(), tt.want) {
				t.Errorf("got %v and the report\n%s\nwant it to end with\n%s", err, got, tt.want)
			}
		})
	}
}
