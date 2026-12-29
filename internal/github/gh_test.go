package github_test

import (
	"errors"
	"testing"

	"github.com/ek-hystax/porthole/internal/github"
)

// The script github-token-from-gh runs a fake gh. This is the case it cannot
// make.
func TestTokenFromGHWithoutGH(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if _, err := github.TokenFromGH(t.Context(), ""); !errors.Is(err, github.ErrNoGH) {
		t.Errorf("err = %v, want ErrNoGH", err)
	}
}
