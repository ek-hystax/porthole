package parity_test

import (
	"fmt"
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

func TestAnAllowedDifferenceInTextIsSkippedAndNamed(t *testing.T) {
	t.Parallel()
	notes := parity.Allowance{
		Name: "notes", Reason: "only gh-pr-tools has them",
		SkipText: func(oldText, _ string) (string, []string) {
			text, _, found := strings.Cut(oldText, "note")
			if !found {
				return oldText, nil
			}
			return text, []string{"the last line"}
		},
	}
	const skipped = "- notes. only gh-pr-tools has them: the last line"
	for name, tt := range map[string]struct{ old, new, want string }{
		"it is there":          {"#7\n\x1b[2mnote\x1b[0m", "#7\n", "same, apart from what is allowed:\n" + skipped},
		"it is not there":      {"#7\n", "#7\n", "same"},
		"beside another":       {"#7\nnote", "#8\n", "Not shown, because it is allowed:\n" + skipped},
		"only in the new text": {"#7\n", "#7\nnote", "note"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := parity.CompareText(tt.old, tt.new, notes)
			if !strings.Contains(got.String(), tt.want) || got.Same() != strings.HasPrefix(tt.want, "same") {
				t.Errorf("got the report\n%s\nwant %q", got, tt.want)
			}
		})
	}
}
