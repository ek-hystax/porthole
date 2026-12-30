package review_test

import (
	"regexp"
	"strings"
	"testing"

	"github.com/ek-hystax/porthole/internal/review"
)

// The expected keys are those of gh-pr-tools. testdata/legacy/SOURCE says where they
// come from.
func TestTicketKeysMatchGhPrTools(t *testing.T) {
	t.Parallel()
	var cases []struct {
		Name        string `json:"name"`
		Prefix      string `json:"prefix"`
		HeadRefName string `json:"headRefName"` // null stays empty
		Title       string `json:"title"`
	}
	readLegacy(t, "tickets.cases.json", &cases)
	var want []struct {
		Name          string `json:"name"`
		Branch        string `json:"branch"` // null stays empty
		BranchOrTitle string `json:"branchOrTitle"`
	}
	readLegacy(t, "tickets.want.json", &want)
	if len(cases) == 0 || len(cases) != len(want) {
		t.Fatalf("got %d cases and %d results, want the same number and at least one", len(cases), len(want))
	}
	for i, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			t.Parallel()
			pattern := review.NewTicketPattern(c.Prefix)
			if got := pattern.Find(c.HeadRefName); got != want[i].Branch {
				t.Errorf("in the branch: got %q, want %q", got, want[i].Branch)
			}
			if got := pattern.Find(c.HeadRefName, c.Title); got != want[i].BranchOrTitle {
				t.Errorf("in the branch or the title: got %q, want %q", got, want[i].BranchOrTitle)
			}
		})
	}
}

func TestTicketKeys(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		prefix string
		texts  []string
		want   string
	}{
		"a lower-case key":                    {"PROJ", []string{"feature/proj-12-queue"}, "PROJ-12"},
		"the first of several in one title":   {"PROJ", []string{"limits", "PROJ-9, PROJ-8 and PROJ-10"}, "PROJ-9"},
		"the branch goes before the title":    {"PROJ", []string{"PROJ-1", "PROJ-2"}, "PROJ-1"},
		"no key":                              {"PROJ", []string{"main", "Raise the limits"}, ""},
		"nothing to look at":                  {"PROJ", nil, ""},
		"another project":                     {"PROJ", []string{"OTHER-12"}, ""},
		"no number":                           {"PROJ", []string{"PROJ-/queue"}, ""},
		"any project when there is no prefix": {"", []string{"other-12"}, "OTHER-12"},
		// This looks like a mistake of gh-pr-tools, and is kept so that both tools show
		// the same tickets.
		"an underscore belongs to the word, so there is no key": {"PROJ", []string{"PROJ-12_queue"}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := review.NewTicketPattern(tt.prefix).Find(tt.texts...); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

// Other people write the branch and the title, and the key goes to the terminal and to
// Jira. So whatever they write, it has the form of a key and comes from the text.
func FuzzTicketKeys(f *testing.F) {
	for _, text := range []string{"PROJ-12", "bug/proj-1309-limits", "PROJ-1a-PROJ-2", "PROJ-12_x", "\x1b[31mPROJ-12\x1b[0m", "éPROJ-12", "\xffPROJ-12\xff", ""} {
		f.Add(text)
	}
	form := regexp.MustCompile(`^PROJ-[0-9]+$`)
	f.Fuzz(func(t *testing.T, text string) {
		pattern := review.NewTicketPattern("PROJ")
		key := pattern.Find(text)
		if key == "" {
			// A key on its own is always found, whatever comes before it.
			if got := pattern.Find(text + " PROJ-7"); got != "PROJ-7" {
				t.Errorf("%q has no key, but with PROJ-7 after it the key is %q", text, got)
			}
			return
		}
		if !form.MatchString(key) {
			t.Errorf("the key of %q is %q", text, key)
		}
		if !strings.Contains(strings.ToUpper(text), key) {
			t.Errorf("the key %q is not in %q", key, text)
		}
		if again := pattern.Find(key); again != key {
			t.Errorf("the key of %q is %q", key, again)
		}
	})
}
