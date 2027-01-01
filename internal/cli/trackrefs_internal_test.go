package cli

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/ek-hystax/porthole/internal/config"
)

// Whatever the argument, what comes out goes into a query of GitHub. There, a negative number
// fails for every PR.
func FuzzParseTrackRef(f *testing.F) {
	for _, text := range []string{
		"12", "#12", "0", "-5", "#-5", "0160", "2147483647", "2147483648", "99999999999999999999", "1e3", "１２", "",
		"PROJ-34", "proj-34", "PROJ-", "-34", "PROJ-34 OR 1", "PROJ-34\n", `PROJ-34"`,
		"https://github.com/yourorg/backend/pull/12/files#r1", "https://github.com/yourorg/web/pull/12", "github.com/yourorg/backend/pull/0",
		"https://yourorg.atlassian.net/browse/PROJ-34", "https://yourorg.atlassian.net/?selectedIssue=PROJ-34%22", "https://%zz",
	} {
		f.Add(text)
	}
	key := regexp.MustCompile(`^[A-Z][A-Z0-9_]*-[0-9]+$`)
	f.Fuzz(func(t *testing.T, text string) {
		for _, prefix := range []string{"", "PROJ"} {
			ref, err := parseTrackRef(text, config.Settings{Repo: "yourorg/backend", JiraPrefix: prefix})
			switch {
			case err != nil:
				if ref != (trackRef{}) {
					t.Errorf("parseTrackRef(%q) = %+v with the error %v", text, ref, err)
				}
			case ref.ticket != "":
				if ref.number != 0 || !key.MatchString(ref.ticket) || !strings.HasPrefix(ref.ticket, prefix) {
					t.Errorf("parseTrackRef(%q) = %+v, want a ticket of %q", text, ref, prefix)
				}
			case ref.number < 1 || ref.number > math.MaxInt32 || !strings.Contains(text, strconv.Itoa(ref.number)):
				t.Errorf("parseTrackRef(%q) = %+v, want a number that is in the text", text, ref)
			}
		}
	})
}

// A prefix like AB2 is only known when the profile has it, so without one it could be wrong,
// but there is no reason to refuse it.
func TestParseTrackRefTakesEveryProjectWithoutAPrefix(t *testing.T) {
	t.Parallel()
	got, err := parseTrackRef("ab2-34", config.Settings{Repo: "yourorg/backend"})
	if want := (trackRef{ticket: "AB2-34"}); err != nil || got != want {
		t.Errorf("parseTrackRef() = %+v, %v, want %+v", got, err, want)
	}
}

func TestTrackListEntries(t *testing.T) {
	t.Parallel()
	const text = "\ufeff1154\r\n" +
		"# Release 42\n" +
		"#\n" +
		"\n" +
		"  #1160\t# the second one\n" +
		"PROJ-34 #later\n" +
		"https://github.com/yourorg/backend/pull/12#discussion_r1 # seen\n" +
		"\t# indented\n" +
		"1204 a note\n" +
		"#1205 a note\n" +
		"1206"
	want := []string{"1154", "#1160", "PROJ-34", "https://github.com/yourorg/backend/pull/12#discussion_r1", "1204 a note", "#1205 a note", "1206"}
	if diff := cmp.Diff(want, trackListEntries(text)); diff != "" {
		t.Errorf("trackListEntries() (-want +got):\n%s", diff)
	}
}
