//go:build parity

package parity_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/ek-hystax/porthole/internal/parity"
)

// TestParity compares Porthole with the installed gh-pr-tools on a live repo.
// PORTHOLE_PARITY_PROFILE names the profile, which both tools must have:
//
//	PORTHOLE_PARITY_PROFILE=backend task parity
//
// PORTHOLE_PARITY_TRACK has arguments for track, such as "12 PROJ-34". Without it, no PR is
// looked up by its number.
//
// The README says how to match the settings of the two first. The report can
// hold private titles and logins, so it goes to the terminal and nowhere else.
func TestParity(t *testing.T) {
	profile := os.Getenv("PORTHOLE_PARITY_PROFILE")
	if profile == "" {
		t.Skip("PORTHOLE_PARITY_PROFILE is not set to the name of a profile")
	}
	// Without -v, Go hides the allowed differences behind an "ok".
	if !testing.Verbose() {
		t.Fatal("run this test with -v, or the report does not show")
	}
	binary := filepath.Join(t.TempDir(), "porthole")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", binary, "github.com/ek-hystax/porthole")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("cannot build Porthole: %v\n%s", err, out)
	}
	named := parity.NamedCases(os.Getenv("PORTHOLE_PARITY_TRACK"))
	if len(named) == 0 {
		t.Log("PORTHOLE_PARITY_TRACK is not set, so this run does not cover PRs and tickets that are named")
	}
	// The cases of prd need a PR of the repo. Without one, the rest is still compared.
	var prdCases []parity.Case
	listed, err := withEmptyCache(t, parity.GhPrTools("gh", profile, t.Output()))(t.Context(), parity.PrdSource...)
	if err == nil {
		prdCases, err = parity.PrdCases(listed.Text)
	}
	if err != nil {
		t.Errorf("prd is not compared: %v", err)
	}
	for _, c := range slices.Concat(parity.Cases, named, prdCases) {
		// One after the other, because GitHub limits how fast one may search.
		t.Run(c.String(), func(t *testing.T) {
			oldTool := withEmptyCache(t, parity.GhPrTools("gh", profile, t.Output()))
			newTool := withEmptyCache(t, parity.Porthole(binary, profile, t.Output()))
			result, err := parity.Check(t.Context(), c, oldTool, newTool, t.Logf)
			switch {
			case errors.Is(err, parity.ErrMoving):
				t.Skip(err)
			case err != nil:
				t.Fatal(err)
			case !result.Same():
				t.Error(result)
			default:
				t.Log(result)
			}
		})
	}
}

// withEmptyCache gives each run of a tool an empty cache of its own, and leaves those
// of the user as they are. A second try would otherwise use the teams of the first,
// and those may be what changed. gh reads XDG_CACHE_HOME too.
func withEmptyCache(t *testing.T, tool parity.Tool) parity.Tool {
	return func(ctx context.Context, args ...string) (parity.Output, error) {
		cache := t.TempDir()
		t.Setenv("XDG_CACHE_HOME", cache)
		t.Setenv("LocalAppData", cache)
		return tool(ctx, args...)
	}
}
