package cli

import (
	"regexp"
	"strings"
	"testing"
)

func TestParsePRRef(t *testing.T) {
	t.Parallel()
	for arg, want := range map[string]prRef{
		"886":     {number: 886},
		"0886":    {number: 886},
		" 886 ":   {number: 886},
		"#886":    {number: 886}, // as Porthole prints it
		"PROJ-45": {ticket: "PROJ-45", branch: "PROJ-45"},
		"proj-45": {ticket: "PROJ-45", branch: "proj-45"},

		"bug/PROJ-45":     {branch: "bug/PROJ-45"},
		"PROJ-45-limits":  {branch: "PROJ-45-limits"},
		"OTHER-45":        {branch: "OTHER-45"},
		"main":            {branch: "main"},
		"fix#12":          {branch: "fix#12"},
		"#":               {branch: "#"},
		"##12":            {branch: "##12"},
		"#12-limits":      {branch: "#12-limits"},
		"release/2026.12": {branch: "release/2026.12"},
		"٤٥":              {branch: "٤٥"},

		"https://yourorg.atlassian.net/browse/PROJ-45":                                               {ticket: "PROJ-45"},
		"https://yourorg.atlassian.net/browse/proj-45/":                                              {ticket: "PROJ-45"},
		"https://yourorg.atlassian.net/browse/PROJ-45?focusedCommentId=7#comment-7":                  {ticket: "PROJ-45"},
		"https://yourorg.atlassian.net/browse/PROJ-45#PROJ-46":                                       {ticket: "PROJ-45"},
		"https://yourorg.atlassian.net/jira/software/projects/PROJ/boards/3?selectedIssue=PROJ-45#x": {ticket: "PROJ-45"},

		"https://github.com/yourorg/backend/pull/886":                {number: 886},
		"https://github.com/yourorg/backend/pull/886/":               {number: 886},
		"https://github.com/yourorg/backend/pull/886#discussion_r12": {number: 886},
		// Not every text after a "#" is a valid fragment.
		"https://github.com/yourorg/backend/pull/886#100%":                           {number: 886},
		"https://yourorg.atlassian.net/browse/PROJ-45#100%#x":                        {ticket: "PROJ-45"},
		"https://github.com/yourorg/backend/pull/886/files?w=1#diff-12":              {number: 886},
		"https://github.com/yourorg/backend/pull/886/commits/0123abc":                {number: 886},
		"HTTPS://www.GitHub.com/YourOrg/Backend/pull/886":                            {number: 886},
		"http://github.com/yourorg/backend/pull/886?notification_referrer_id=PROJ-4": {number: 886},
	} {
		got, err := parsePRRef(arg, "yourorg/backend", "PROJ")
		if err != nil || got != want {
			t.Errorf("%q: got %+v and %v, want %+v", arg, got, err, want)
		}
	}
	// Without a prefix, every project counts.
	if got, err := parsePRRef("https://yourorg.atlassian.net/browse/OTHER-45", "yourorg/backend", ""); err != nil || got != (prRef{ticket: "OTHER-45"}) {
		t.Errorf("got %+v and %v, want the ticket OTHER-45", got, err)
	}
}

func TestParsePRRefErrors(t *testing.T) {
	t.Parallel()
	for arg, want := range map[string]string{
		"":                            "the argument is empty",
		"  ":                          "the argument is empty",
		"0":                           "0 is not the number of a PR",
		"2147483648":                  "2147483648 is not the number of a PR",
		"99999999999999999999":        "99999999999999999999 is not the number of a PR",
		"#0":                          "0 is not the number of a PR",
		"https://example.com/%z":      `"https://example.com/%z" is not a valid link`,
		"https://example.com/%z#100%": `"https://example.com/%z#100%" is not a valid link`,
		"https://github.com/yourorg/backend/issues/886#100%":                     `the link "https://github.com/yourorg/backend/issues/886#100%" leads to no PR`,
		"https://yourorg.atlassian.net/browse/OTHER-45":                          `the link "https://yourorg.atlassian.net/browse/OTHER-45" leads to no PR, and to no ticket that starts with PROJ-`,
		"https://yourorg.atlassian.net/browse/#PROJ-45":                          "leads to no PR, and to no ticket",
		"https://github.com/yourorg/backend/issues/886":                          "leads to no PR",
		"https://github.com/yourorg/backend/tree/PROJ-45":                        "leads to no PR",
		"https://github.com/yourorg/backend/pull/new":                            "leads to no PR",
		"https://github.com/yourorg/backend/pull/0":                              "0 is not the number of a PR",
		"https://github.com/yourorg/web/pull/886":                                "the link is to a PR of yourorg/web, and the repo of the profile is yourorg/backend",
		"https://github.com.example.com/yourorg/backend/pull/886":                "leads to no PR",
		"https://github.example.com/yourorg/backend/pull/886?selectedIssue=AB-1": "leads to no PR",
	} {
		got, err := parsePRRef(arg, "yourorg/backend", "PROJ")
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %+v and the error %v, want one with %q", arg, got, err, want)
		}
	}
}

// Whatever the user types or pastes, the result is one of the forms, and a number or a key
// in it is safe to send to GitHub.
func FuzzParsePRRef(f *testing.F) {
	for _, arg := range []string{
		"886", "#886", "#", "PROJ-45", "proj-45", "bug/PROJ-45", "", "-1", "\xff", "\x1b[31m7",
		"https://yourorg.atlassian.net/browse/PROJ-45", "https://x?selectedIssue=PROJ-1",
		"https://github.com/yourorg/backend/pull/886/files", "https://github.com/yourorg/web/pull/886", "https://%zz", "http://[", "https://",
	} {
		f.Add(arg)
	}
	key := regexp.MustCompile(`^PROJ-[0-9]+$`)
	f.Fuzz(func(t *testing.T, arg string) {
		ref, err := parsePRRef(arg, "yourorg/backend", "PROJ")
		if err != nil {
			if ref != (prRef{}) {
				t.Errorf("%q gives %+v and the error %v", arg, ref, err)
			}
			return
		}
		switch {
		case ref.number != 0:
			if ref.number < 0 || ref.number > 1<<31-1 || ref.ticket != "" || ref.branch != "" {
				t.Errorf("%q gives %+v", arg, ref)
			}
		case ref.ticket == "" && ref.branch == "":
			t.Errorf("%q gives nothing and no error", arg)
		case ref.ticket != "" && !key.MatchString(ref.ticket):
			t.Errorf("the ticket of %q is %q", arg, ref.ticket)
		case ref.branch != "" && ref.branch != strings.TrimSpace(arg):
			t.Errorf("the branch of %q is %q", arg, ref.branch)
		}
		if isLink(strings.TrimSpace(arg)) && !strings.Contains(arg, "#") {
			if again, err := parsePRRef(strings.TrimSpace(arg)+"#PROJ-7%", "yourorg/backend", "PROJ"); err != nil || again != ref {
				t.Errorf("%q gives %+v, but with a fragment %+v and %v", arg, ref, again, err)
			}
		}
	})
}
