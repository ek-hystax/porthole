package teamcache_test

import (
	"slices"
	"testing"
	"time"

	"github.com/ek-hystax/porthole/internal/review"
	"github.com/ek-hystax/porthole/internal/teamcache"
)

func TestMembers(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 29, 14, 0, 0, 0, time.UTC)
	cache := teamcache.Cache{Dir: t.TempDir(), Lifetime: time.Hour, Now: func() time.Time { return now }}
	if err := cache.PutMembers("me", "yourorg/web", []string{"ann", "bob"}, now); err != nil {
		t.Fatal(err)
	}
	if err := cache.PutMembers("me", "yourorg/empty", nil, now); err != nil {
		t.Fatal(err)
	}
	// The teams of the user are another entry.
	if err := cache.Put("yourorg", "me", &review.Teams{}, now); err != nil {
		t.Fatal(err)
	}
	check := func(viewer, team string, want []string, wantKnown bool) {
		t.Helper()
		if got, known := cache.Members(viewer, team); known != wantKnown || !slices.Equal(got, want) {
			t.Errorf("%s as %s: got %v and %v, want %v and %v", team, viewer, got, known, want, wantKnown)
		}
	}
	check("me", "yourorg/web", []string{"ann", "bob"}, true)
	check("Me", "YourOrg/web", []string{"ann", "bob"}, true)
	check("me", "yourorg/empty", nil, true)
	check("me", "yourorg/ops", nil, false)
	check("me", "otherorg/web", nil, false)
	// Someone else may not be allowed to see the team.
	check("ann", "yourorg/web", nil, false)
	now = now.Add(time.Hour)
	check("me", "yourorg/web", nil, false)
}
