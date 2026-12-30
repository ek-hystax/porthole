package teamcache_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/ek-hystax/porthole/internal/review"
	"github.com/ek-hystax/porthole/internal/teamcache"
)

// clock is a time that a test can change.
type clock struct{ now time.Time }

// newCache returns an empty cache with a lifetime of one hour, and its clock.
func newCache(t *testing.T) (teamcache.Cache, *clock) {
	t.Helper()
	c := &clock{time.Date(2026, 12, 29, 12, 0, 0, 0, time.FixedZone("", 2*60*60))}
	dir := filepath.Join(t.TempDir(), "caches", "porthole") // neither directory is there yet
	return teamcache.Cache{Dir: dir, Lifetime: time.Hour, Now: func() time.Time { return c.now }}, c
}

func put(t *testing.T, c teamcache.Cache, org, login string, teams *review.Teams) {
	t.Helper()
	if err := c.Put(org, login, teams, c.Now()); err != nil {
		t.Fatal(err)
	}
}

func checkGet(t *testing.T, c teamcache.Cache, org, login string, want *review.Teams) {
	t.Helper()
	got, _ := c.Get(org, login)
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("Get(%q, %q) mismatch (-want +got):\n%s", org, login, diff)
	}
}

func teamNamed(name string) *review.Teams {
	return &review.Teams{List: []review.Team{{Name: name, Members: []string{"ann"}}}}
}

func TestAHitReturnsWhatWasStored(t *testing.T) {
	t.Parallel()
	for name, teams := range map[string]*review.Teams{
		"two teams": {List: []review.Team{
			{Name: "yourorg/backend", Above: []string{"yourorg/everyone"}, Members: []string{"ann", "bob"}},
			{Name: "yourorg/web", Members: []string{"ann"}},
		}},
		"a team that lacks members":      {List: []review.Team{{Name: "yourorg/web", Members: []string{"ann"}, MoreMembers: true}}},
		"more teams than were looked at": {List: []review.Team{{Name: "yourorg/web"}}, More: true},
		// Knowing that there are none is worth a request too.
		"no teams": {},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c, _ := newCache(t)
			checkGet(t, c, "yourorg", "ann", nil)
			put(t, c, "yourorg", "ann", teams)
			got, _ := c.Get("yourorg", "ann")
			if got == nil {
				t.Fatal("got nothing")
			}
			if diff := cmp.Diff(teams, got, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestAnEntryExpires(t *testing.T) {
	t.Parallel()
	c, clock := newCache(t)
	put(t, c, "yourorg", "ann", teamNamed("yourorg/web"))
	saved := clock.now
	for _, tt := range []struct {
		age  time.Duration
		kept bool
	}{
		{0, true},
		{59*time.Minute + 59*time.Second, true},
		{time.Hour, false},
		{24 * time.Hour, false},
		{-time.Second, false}, // the clock was set back
	} {
		clock.now = saved.Add(tt.age)
		if got, _ := c.Get("yourorg", "ann"); (got != nil) != tt.kept {
			t.Errorf("after %v: got %+v, want something: %v", tt.age, got, tt.kept)
		}
	}
	// A new entry replaces the old one and starts a new hour.
	clock.now = saved.Add(2 * time.Hour)
	put(t, c, "yourorg", "ann", teamNamed("yourorg/ops"))
	clock.now = clock.now.Add(59 * time.Minute)
	if got, _ := c.Get("yourorg", "ann"); got == nil || got.List[0].Name != "yourorg/ops" {
		t.Errorf("got %+v, want the new entry", got)
	}
}

// Members that are added later do not make the list of teams any newer.
func TestAnEntryKeepsTheTimeOfItsLookup(t *testing.T) {
	t.Parallel()
	c, clock := newCache(t)
	saved := clock.now
	put(t, c, "yourorg", "ann", teamNamed("yourorg/web"))
	clock.now = saved.Add(59 * time.Minute)
	teams, at := c.Get("yourorg", "ann")
	if !at.Equal(saved) {
		t.Fatalf("the entry is from %v, want %v", at, saved)
	}
	if err := c.Put("yourorg", "ann", teams, at); err != nil {
		t.Fatal(err)
	}
	clock.now = saved.Add(time.Hour)
	checkGet(t, c, "yourorg", "ann", nil)
}

// A run can take so long that the teams it started with are too old at its end. Another
// one has looked them up again by then.
func TestTeamsThatAreTooOldDoNotReplaceNewerOnes(t *testing.T) {
	t.Parallel()
	c, clock := newCache(t)
	old := clock.now
	clock.now = old.Add(time.Hour)
	put(t, c, "yourorg", "ann", teamNamed("yourorg/ops"))
	if err := c.Put("yourorg", "ann", teamNamed("yourorg/web"), old); err != nil {
		t.Fatal(err)
	}
	if got, _ := c.Get("yourorg", "ann"); got == nil || got.List[0].Name != "yourorg/ops" {
		t.Errorf("got %+v, want the newer teams", got)
	}
}

func TestEachAccountAndOrganizationHasItsOwnEntry(t *testing.T) {
	t.Parallel()
	c, _ := newCache(t)
	pairs := [][2]string{{"yourorg", "ann"}, {"yourorg", "bob"}, {"otherorg", "ann"}, {"a-b", "c"}, {"a", "b-c"}, {"nul", "con"}}
	for _, p := range pairs {
		checkGet(t, c, p[0], p[1], nil)
		put(t, c, p[0], p[1], teamNamed(p[0]+"/team-of-"+p[1]))
	}
	for _, p := range pairs {
		got, _ := c.Get(p[0], p[1])
		if want := p[0] + "/team-of-" + p[1]; got == nil || got.List[0].Name != want {
			t.Errorf("Get(%q, %q) = %+v, want %s", p[0], p[1], got, want)
		}
	}
	// GitHub ignores the case of both names.
	if got, _ := c.Get("YourOrg", "Ann"); got == nil || got.List[0].Name != "yourorg/team-of-ann" {
		t.Errorf("with other upper and lower case: got %+v, want the entry of ann", got)
	}
}

// A file that someone copied, cut short or changed must not decide what is listed.
func TestAFileThatCannotBeUsedCountsAsNone(t *testing.T) {
	t.Parallel()
	good := `{"format": 1, "org": "yourorg", "login": "ann", "savedAt": "2026-12-29T10:00:00Z", "teams": [], "moreTeams": false}`
	for name, tt := range map[string]struct {
		text string
		used bool
	}{
		"as it should be":      {good, true},
		"empty":                {"", false},
		"cut short":            {good[:len(good)/2], false},
		"another account":      {strings.Replace(good, `"ann"`, `"bob"`, 1), false},
		"another organization": {strings.Replace(good, `"yourorg"`, `"otherorg"`, 1), false},
		"another format":       {strings.Replace(good, `"format": 1`, `"format": 2`, 1), false},
		"no time":              {strings.Replace(good, `"savedAt"`, `"other"`, 1), false},
		"an empty object":      {`{}`, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c, _ := newCache(t)
			put(t, c, "yourorg", "ann", &review.Teams{})
			files, err := filepath.Glob(filepath.Join(c.Dir, "*"))
			if err != nil || len(files) != 1 {
				t.Fatalf("got the files %v and %v, want one", files, err)
			}
			if err := os.WriteFile(files[0], []byte(tt.text), 0o600); err != nil {
				t.Fatal(err)
			}
			if got, _ := c.Get("yourorg", "ann"); (got != nil) != tt.used {
				t.Errorf("got %+v, want something: %v", got, tt.used)
			}
			put(t, c, "yourorg", "ann", teamNamed("yourorg/web"))
			if got, _ := c.Get("yourorg", "ann"); got == nil {
				t.Error("the next Put did not replace the file")
			}
		})
	}
}

func TestPutSaysWhenItCannotWrite(t *testing.T) {
	t.Parallel()
	c, _ := newCache(t)
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	c.Dir = file // not a directory
	if err := c.Put("yourorg", "ann", &review.Teams{}, c.Now()); err == nil {
		t.Error("got no error")
	}
}

func TestOnlyTheUserCanReadTheCache(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("file modes say nothing on Windows")
	}
	c, _ := newCache(t)
	put(t, c, "yourorg", "ann", &review.Teams{})
	entries, err := os.ReadDir(c.Dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("got %v and %v, want one file", entries, err)
	}
	for path, want := range map[string]os.FileMode{c.Dir: 0o700, filepath.Join(c.Dir, entries[0].Name()): 0o600} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("mode of %s = %o, want %o", path, got, want)
		}
	}
}

func TestDir(t *testing.T) {
	t.Parallel()
	home, xdg, local := t.TempDir(), t.TempDir(), t.TempDir()
	tests := map[string]struct {
		goos string
		env  map[string]string
		want string // "" for an error
	}{
		"Linux":                     {"linux", map[string]string{"HOME": home}, filepath.Join(home, ".cache", "porthole")},
		"macOS":                     {"darwin", map[string]string{"HOME": home}, filepath.Join(home, "Library", "Caches", "porthole")},
		"Windows":                   {"windows", map[string]string{"HOME": home, "XDG_CACHE_HOME": xdg, "LocalAppData": local}, filepath.Join(local, "porthole")},
		"XDG_CACHE_HOME on Linux":   {"linux", map[string]string{"HOME": home, "XDG_CACHE_HOME": xdg}, filepath.Join(xdg, "porthole")},
		"XDG_CACHE_HOME on macOS":   {"darwin", map[string]string{"HOME": home, "XDG_CACHE_HOME": xdg}, filepath.Join(xdg, "porthole")},
		"a relative XDG_CACHE_HOME": {"linux", map[string]string{"HOME": home, "XDG_CACHE_HOME": "cache"}, ""},
		"no HOME":                   {"linux", nil, ""},
		"no HOME on macOS":          {"darwin", nil, ""},
		"no LocalAppData":           {"windows", map[string]string{"HOME": home}, ""},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := teamcache.Dir(tt.goos, func(name string) string { return tt.env[name] })
			if got != tt.want || (err != nil) != (tt.want == "") {
				t.Errorf("Dir() = %q, %v, want %q", got, err, tt.want)
			}
		})
	}
}
