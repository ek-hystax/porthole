package table_test

import (
	"strings"
	"testing"

	"github.com/ek-hystax/porthole/internal/table"
)

func TestALineHasNoCodesOfOthers(t *testing.T) {
	t.Parallel()
	cell := table.Cell{{Text: "a\x1b[2Jb\nc", Style: table.Green}, {Text: " d"}}
	for want, format := range map[string]table.Format{
		"ab c d\n":                {},
		"\x1b[32mab c\x1b[0m d\n": {Colours: true},
	} {
		var b strings.Builder
		if err := cell.PrintLine(&b, format); err != nil {
			t.Fatal(err)
		}
		checkText(t, want, b.String())
	}
}
