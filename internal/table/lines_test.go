package table_test

import (
	"strings"
	"testing"

	"github.com/ek-hystax/porthole/internal/table"
)

func TestPrintLines(t *testing.T) {
	t.Parallel()
	lines := []table.Cell{
		{{Text: "#7", Style: table.Green}, {Text: "  Two\nlines \x1b[2J"}},
		nil,
		{{Text: "here", Link: "https://example.com"}},
	}
	for want, format := range map[string]table.Format{
		"#7  Two lines \n\nhere\n": {},
		"\x1b[32m#7\x1b[0m  Two lines \n\n\x1b]8;;https://example.com\x1b\\here\x1b]8;;\x1b\\\n": {Colours: true, Links: true},
	} {
		var got strings.Builder
		if err := table.PrintLines(&got, format, lines); err != nil || got.String() != want {
			t.Errorf("got %q and %v, want %q", got.String(), err, want)
		}
	}
}

func TestPadding(t *testing.T) {
	t.Parallel()
	pad := table.Padding([]string{"ann", "修正", "\x1b[31mx"})
	for text, want := range map[string]int{"ann": 1, "修正": 0, "\x1b[31mx": 3} {
		if got := pad(text); got.Text != strings.Repeat(" ", want) {
			t.Errorf("%q: got %q, want %d spaces", text, got.Text, want)
		}
	}
}
