package parity_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/ek-hystax/porthole/internal/parity"
)

// todoCase is the case of "todo --json", with the differences it allows.
func todoCase(t *testing.T) parity.Case {
	t.Helper()
	return caseOf(t, "todo --json")
}

func caseOf(t *testing.T, command string) parity.Case {
	t.Helper()
	i := slices.IndexFunc(parity.Cases, func(c parity.Case) bool { return c.String() == command })
	if i < 0 {
		t.Fatalf("there is no case for %s", command)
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

// gh-pr-tools loses the threads of every PR or of none. When only some of them have null, it is
// for another reason. All of them also have null when its request for the threads fails, and
// then it says nothing.
func TestTrackOnlyAllowsThatAllThreadsAreLost(t *testing.T) {
	t.Parallel()
	const (
		lost    = `{"number": 5, "title": "One", "threads": null, "threadsTruncated": false}`
		some    = `{"number": 5, "title": "One", "threads": [{"id": "a"}], "threadsTruncated": true}`
		other   = `{"number": 6, "title": "Two", "threads": [], "threadsTruncated": false}`
		tooLong = "gh pr-tools track: showing the oldest 50 open PRs\n/lib/common.sh: line 728: /usr/bin/jq: Argument list too long\n"
	)
	for name, tt := range map[string]struct {
		old, errors string // of gh-pr-tools
		new         string
		want        string // a part of the report
		same        bool
	}{
		"all are lost":                 {document(lost), tooLong, document(some), "#5", true},
		"all are lost without a word":  {document(lost), "", document(some), "threads", false},
		"all are lost beside a notice": {document(lost), "gh pr-tools track: showing the oldest 50 open PRs\n", document(some), "threads", false},
		"one is lost":                  {document(lost, other), tooLong, document(some, other), "threads", false},
		"Porthole has none":            {document(some), tooLong, document(lost), "threads", false},
		"both have none":               {document(lost), tooLong, document(lost), "same", true},
		"something else differs too":   {document(strings.Replace(lost, "One", "Zero", 1)), tooLong, document(some), "title", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tool := func(output parity.Output) parity.Tool {
				return func(context.Context, ...string) (parity.Output, error) { return output, nil }
			}
			got, err := parity.Check(t.Context(), caseOf(t, "track --json"),
				tool(parity.Output{Text: tt.old, Errors: tt.errors}), tool(parity.Output{Text: tt.new, Errors: tooLong}), t.Logf)
			if err != nil || got.Same() != tt.same || !strings.Contains(got.String(), tt.want) {
				t.Errorf("got %v and the report\n%s\nwant same = %v and %q", err, got, tt.same, tt.want)
			}
		})
	}
}

func TestTheCasesForNamedPRs(t *testing.T) {
	t.Parallel()
	for arguments, want := range map[string][]string{
		"":              nil,
		"  ":            nil,
		"12 PROJ-34 \n": {"track --json 12 PROJ-34", "track --long 12 PROJ-34"},
	} {
		var got []string
		for _, c := range parity.NamedCases(arguments) {
			if asJSON := slices.Contains(c.Args, "--json"); c.Text == asJSON {
				t.Errorf("%s: Text = %v, want %v", c, c.Text, !asJSON)
			}
			got = append(got, c.String())
		}
		if !slices.Equal(got, want) {
			t.Errorf("NamedCases(%q) = %q, want %q", arguments, got, want)
		}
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
