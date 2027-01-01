package review_test

import (
	"testing"

	"github.com/ek-hystax/porthole/internal/review"
)

// The results for ASCII are those of the search of gh-pr-tools: jq 'test("\\bPROJ-12\\b"; "i")'.
func TestTitleNamesTicket(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]bool{
		"PROJ-12: Limit the exports":   true,
		"proj-12. Limit the exports":   true,
		"Limit the exports (PROJ-12)":  true,
		"PROJ-9, PROJ-12 and PROJ-120": true,
		"PROJ-12-UI. Show the limits":  true,
		"PROJ-12":                      true,
		"PROJ-120: Limit the exports":  false,
		"PROJ-1: Limit the exports":    false,
		"XPROJ-12: Limit the exports":  false,
		"PROJ-12_queue":                false,
		"PROJ 12":                      false,
		"éPROJ-12":                     false,
		"":                             false,
	} {
		if got := (review.PR{Title: text, Branch: "PROJ-12"}).TitleNamesTicket("PROJ-12"); got != want {
			t.Errorf("%q names PROJ-12: got %v, want %v", text, got, want)
		}
	}
}
