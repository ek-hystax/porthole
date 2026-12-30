package parity_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/ek-hystax/porthole/internal/parity"
)

func TestJSONWithAnotherTimeAndKeyOrderIsTheSame(t *testing.T) {
	t.Parallel()
	got, err := parity.CompareJSON(
		`{"generatedAt": "2026-12-01T09:00:00Z", "viewer": "your-login", "prs": [{"number": 1, "title": "One"}]}`,
		`{"prs":[{"title":"One","number":1}],"viewer":"your-login","generatedAt":"2026-12-01T09:00:07Z"}`)
	if err != nil || got.String() != "same" {
		t.Errorf("got %q, %v, want same", got, err)
	}
}

func TestJSONDifferences(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		old, new string
		want     []string // parts of the report
	}{
		"a field of the document": {
			`{"viewer": "ann", "prs": []}`, `{"viewer": "bob", "prs": []}`, []string{"viewer", "ann", "bob"},
		},
		"a field of a PR, which the report names": {
			`{"prs": [{"number": 1, "a": 1, "b": 1, "c": 1, "d": 1, "title": "One"}]}`,
			`{"prs": [{"number": 1, "a": 1, "b": 1, "c": 1, "d": 1, "title": "Two"}]}`,
			[]string{"#1", "title", "One", "Two"},
		},
		"the order of the PRs": {
			`{"prs": [{"number": 1}, {"number": 2}]}`, `{"prs": [{"number": 2}, {"number": 1}]}`, []string{"#1", "#2"},
		},
		"the order of a list in a PR": {
			`{"prs": [{"number": 1, "approvers": ["ann", "bob"]}]}`, `{"prs": [{"number": 1, "approvers": ["bob", "ann"]}]}`,
			[]string{"#1", "approvers"},
		},
		"a PR that only Porthole has": {`{"prs": []}`, `{"prs": [{"number": 7}]}`, []string{"#7"}},
		"a PR that is there twice":    {`{"prs": [{"number": 7}]}`, `{"prs": [{"number": 7}, {"number": 7}]}`, []string{"+", "number"}},
		"null in place of a list":     {`{"prs": []}`, `{"prs": null}`, []string{"prs"}},
		"a missing field that is null in the old document": {
			`{"prs": [{"number": 1, "threads": null}]}`, `{"prs": [{"number": 1}]}`, []string{"#1", "threads"},
		},
		"no generation time": {`{"generatedAt": "2026-12-01T09:00:00Z"}`, `{}`, []string{"generatedAt"}},
		// Two PRs with one number hide the first of them in a report by number.
		"a field of the first of two PRs with one number": {
			`{"prs": [{"number": 7, "a": 1}, {"number": 7}]}`, `{"prs": [{"number": 7, "a": 2}, {"number": 7}]}`, []string{`"a"`},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := parity.CompareJSON(tt.old, tt.new)
			if err != nil || got.Same() {
				t.Fatalf("got %q, %v, want a difference", got, err)
			}
			for _, part := range tt.want {
				if !strings.Contains(got.String(), part) {
					t.Errorf("the report does not have %q:\n%s", part, got)
				}
			}
		})
	}
}

func TestTheReportNamesEveryPRWhenOneListIsEmpty(t *testing.T) {
	t.Parallel()
	const count = 30
	var prs []string
	for i := range count {
		prs = append(prs, fmt.Sprintf(`{"number": %d}`, 101+i))
	}
	full, empty := `{"prs": [`+strings.Join(prs, ", ")+`]}`, `{"prs": []}`
	for name, documents := range map[string][2]string{"Porthole's": {full, empty}, "the old": {empty, full}} {
		got, err := parity.CompareJSON(documents[0], documents[1])
		if err != nil {
			t.Fatal(err)
		}
		for i := range count {
			if number := fmt.Sprintf("#%d", 101+i); !strings.Contains(got.String(), number) {
				t.Errorf("%s list is empty, and the report does not have %s:\n%s", name, number, got)
			}
		}
	}
}

func TestOutputThatIsNotADocumentIsAnError(t *testing.T) {
	t.Parallel()
	const document = `{"prs": []}`
	for _, text := range []string{"", "null", "[]", "not JSON"} {
		if got, err := parity.CompareJSON(text, document); err == nil {
			t.Errorf("old %q: got %q, want an error", text, got)
		}
		if got, err := parity.CompareJSON(document, text); err == nil {
			t.Errorf("new %q: got %q, want an error", text, got)
		}
	}
}

func TestTextWithOtherColoursAndLinksIsTheSame(t *testing.T) {
	t.Parallel()
	const plain = "PR    AUTHOR\n#101  ann\n"
	tests := map[string]string{
		"no codes":                    plain,
		"colours":                     "\x1b[2mPR    AUTHOR\x1b[0m\n#101  \x1b[1;31mann\x1b[m\n",
		"colours with many values":    "PR    AUTHOR\n#101  \x1b[38;5;12mann\x1b[0m\n",
		"links as gh-pr-tools writes": "PR    AUTHOR\n\x1b]8;;https://github.com/yourorg/backend/pull/101\x1b\\\x1b[4;36m#101\x1b[0m\x1b]8;;\x1b\\  ann\n",
		"links that end with BEL":     "PR    AUTHOR\n\x1b]8;id=1;https://github.com/yourorg/backend/pull/101\a#101\x1b]8;;\a  ann\n",
	}
	for name, text := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := parity.CompareText(text, plain); got.String() != "same" {
				t.Errorf("old with codes: %s", got)
			}
			if got := parity.CompareText(plain, text); got.String() != "same" {
				t.Errorf("new with codes: %s", got)
			}
		})
	}
}

func TestTextDifferences(t *testing.T) {
	t.Parallel()
	tests := map[string]struct{ old, new, want string }{
		"a word":                 {"#101  ann\n#102  bob\n", "#101  ann\n#102  cid\n", "cid"},
		"the width of a column":  {"#101  ann\n", "#101   ann\n", "#101   ann"},
		"the end of a line":      {"#101  ann\n", "#101  ann  \n", "ann  "},
		"a missing last newline": {"#101  ann\n", "#101  ann", "ann"},
		// Only colours and links are taken out.
		"a code that clears the screen": {"ann\n", "\x1b[2Jann\n", "ann"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := parity.CompareText(tt.old, tt.new)
			if got.Same() || !strings.Contains(got.String(), tt.want) {
				t.Errorf("got the report\n%s\nwant a difference with %q", got, tt.want)
			}
		})
	}
}

// jiraAllowance is the only difference that the table of todo may have.
func jiraAllowance(t *testing.T) parity.Allowance {
	t.Helper()
	i := slices.IndexFunc(parity.Cases, func(c parity.Case) bool { return c.String() == "todo" })
	if i < 0 || len(parity.Cases[i].Allowed) != 1 {
		t.Fatal("there is no case for the table of todo with one allowed difference")
	}
	return parity.Cases[i].Allowed[0]
}

const skippedJira = "- Jira columns, until ticket 10. Porthole does not show tickets yet: JIRA, JIRA STATUS"

func TestTheJiraColumnsAreAllowed(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct{ old, new string }{
		"in the middle": {
			"PR  SINCE   JIRA    JIRA STATUS  AGE   \n#7  1d ago  PROJ-1  Ready        1w ago\n",
			"PR  SINCE   AGE   \n#7  1d ago  1w ago\n",
		},
		"at the end": {
			"PR  SINCE   JIRA    JIRA STATUS    \n#7  1d ago  PROJ-1  Ready for tests\n",
			"PR  SINCE \n#7  1d ago\n",
		},
		"without PRs":        {"PR  SINCE  JIRA  JIRA STATUS\n", "PR  SINCE\n"},
		"a wide character":   {"PR  TITLE  JIRA  JIRA STATUS  AGE\n#7  é…     -     -            1d \n", "PR  TITLE  AGE\n#7  é…     1d \n"},
		"with a colour code": {"\x1b[2mPR  JIRA  JIRA STATUS\x1b[0m\n#7  \x1b[2m-\x1b[0m     -          \n", "PR\n#7\n"},
		// The header has a watched login in the case that the profile has.
		"a login with the name of a column": {"PR  JIRA  AGE  JIRA  JIRA STATUS\n#7  1     1d   -     -          \n", "PR  JIRA  AGE\n#7  1     1d \n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := parity.CompareText(tt.old, tt.new, jiraAllowance(t))
			if want := "same, apart from what is allowed:\n" + skippedJira; got.String() != want {
				t.Errorf("got the report\n%s\nwant\n%s", got, want)
			}
		})
	}
}

func TestDifferencesBesideTheJiraColumns(t *testing.T) {
	t.Parallel()
	const (
		oldTable = "PR  SINCE   JIRA    JIRA STATUS  AGE   \n#7  1d ago  PROJ-1  Ready        1w ago\n#8  2d ago  -       -            2w ago\n"
		newTable = "PR  SINCE   AGE   \n#7  1d ago  1w ago\n#8  2d ago  2w ago\n"
	)
	replaced := func(text, from, to string) string {
		if !strings.Contains(text, from) {
			t.Fatalf("%q is not in the table", from)
		}
		return strings.Replace(text, from, to, 1)
	}
	for name, tt := range map[string]struct {
		old, new string
		want     string
		skipped  bool
	}{
		"to the left":             {oldTable, replaced(newTable, "1d ago", "3d ago"), "3d ago", true},
		"to the right":            {oldTable, replaced(newTable, "1w ago", "3w ago"), "3w ago", true},
		"a title to the right":    {oldTable, replaced(newTable, "AGE", "OLD"), "OLD", true},
		"a missing column":        {oldTable, "PR  SINCE \n#7  1d ago\n#8  2d ago\n", "AGE", true},
		"the width of the gap":    {oldTable, replaced(newTable, "1d ago  1w", "1d ago   1w"), "ago   1w", true},
		"a missing PR":            {oldTable, replaced(newTable, "#8  2d ago  2w ago\n", ""), "#8", true},
		"another line at the end": {oldTable + "a note\n", newTable, "a note", false},
		"a Jira cell that is too wide": {
			replaced(oldTable, "PROJ-1  Ready        1w", "PROJ-1  Ready for tests  1w"), newTable, "Ready for tests", false,
		},
		// Once Porthole has the columns they are compared, even with the allowance.
		"Porthole has the columns too": {oldTable, replaced(oldTable, "PROJ-1", "TASK-9"), "TASK-9", false},
		"only one of the columns":      {"PR  JIRA\n#7  -   \n", "PR\n#7\n", "JIRA", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := parity.CompareText(tt.old, tt.new, jiraAllowance(t))
			if got.Same() || !strings.Contains(got.String(), tt.want) {
				t.Errorf("got the report\n%s\nwant a difference with %q", got, tt.want)
			}
			if skipped := strings.HasSuffix(got.String(), "Not shown, because it is allowed:\n"+skippedJira); skipped != tt.skipped {
				t.Errorf("the report names the Jira columns: %v, want %v:\n%s", skipped, tt.skipped, got)
			}
		})
	}
}
