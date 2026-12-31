package table_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/ek-hystax/porthole/internal/table"
)

func render(t *testing.T, tab table.Table, format table.Format) string {
	t.Helper()
	var b strings.Builder
	if err := tab.Print(&b, format); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func checkText(t *testing.T, want, got string) {
	t.Helper()
	if got != want {
		t.Errorf("got\n%q\nwant\n%q", got, want)
	}
}

func TestColumnsAreAsWideAsTheirWidestCell(t *testing.T) {
	t.Parallel()
	got := render(t, table.Table{
		Header: []string{"PR", "AUTHOR"},
		Rows: [][]table.Cell{
			{table.Text(table.Plain, "#1024"), table.Text(table.Cyan, "ann")},
			{{{Text: "#"}, {Text: "7", Style: table.Red}}, table.Text(table.Cyan, "someone")},
		},
	}, table.Format{})
	checkText(t, "PR     AUTHOR \n#1024  ann    \n#7     someone\n", got)
}

func TestATableWithoutRowsHasItsHeader(t *testing.T) {
	t.Parallel()
	checkText(t, "PR  AUTHOR\n", render(t, table.Table{Header: []string{"PR", "AUTHOR"}}, table.Format{}))
}

// A reader sees cells of a terminal and not characters. After each title the next
// column has to start at the same place.
func TestWidthIsThatOnTheScreen(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		text  string
		cells int
	}{
		"ASCII":                              {"abcd", 4},
		"an accent":                          {"é", 1},
		"an accent of its own":               {"e\u0301", 1},
		"Chinese":                            {"修正", 4},
		"an emoji":                           {"🚢", 2},
		"an emoji of a text character":       {"⚠\ufe0f", 2},
		"an emoji made of several":           {"👩\u200d💻", 2},
		"an emoji with a skin tone":          {"👍🏽", 2},
		"a flag":                             {"🇩🇪", 2},
		"punctuation that is not in ASCII":   {"… — →", 5},
		"a space that is not a line's break": {"\u00a0", 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := render(t, table.Table{Header: []string{"12345", "B"}, Rows: [][]table.Cell{{table.Text(table.Plain, tt.text), table.Text(table.Plain, "b")}}}, table.Format{})
			checkText(t, "12345  B\n"+tt.text+strings.Repeat(" ", 5-tt.cells)+"  b\n", got)
		})
	}
}

func TestAWideCellMakesItsColumnWider(t *testing.T) {
	t.Parallel()
	got := render(t, table.Table{Header: []string{"A", "B"}, Rows: [][]table.Cell{
		{table.Text(table.Plain, "修正"), table.Text(table.Plain, "b")}, {table.Text(table.Plain, "ab"), table.Text(table.Plain, "b")},
	}}, table.Format{})
	checkText(t, "A     B\n修正  b\nab    b\n", got)
}

func TestColoursAndLinks(t *testing.T) {
	t.Parallel()
	tab := table.Table{Header: []string{"PR", "BY"}, Rows: [][]table.Cell{{
		{{Text: "#7", Style: table.Linked, Link: "https://github.com/yourorg/backend/pull/7"}},
		{{Text: "a", Style: table.BoldRed}, {Text: "b"}},
	}}}
	const start, end = "\x1b]8;;https://github.com/yourorg/backend/pull/7\x1b\\", "\x1b]8;;\x1b\\"
	for name, tt := range map[string]struct {
		format table.Format
		want   string
	}{
		"none":    {table.Format{}, "PR  BY\n#7  ab\n"},
		"colours": {table.Format{Colours: true}, "\x1b[2mPR  BY\x1b[0m\n\x1b[4;36m#7\x1b[0m  \x1b[1;31ma\x1b[0mb\n"},
		"links":   {table.Format{Links: true}, "PR  BY\n" + start + "#7" + end + "  ab\n"},
		"both":    {table.Format{Colours: true, Links: true}, "\x1b[2mPR  BY\x1b[0m\n" + start + "\x1b[4;36m#7\x1b[0m" + end + "  \x1b[1;31ma\x1b[0mb\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			checkText(t, tt.want, render(t, tab, tt.format))
		})
	}
}

func TestClean(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct{ text, want string }{
		"nothing to do":               {"Fix the 🚢 [31m of a naïve title", "Fix the 🚢 [31m of a naïve title"},
		"a colour":                    {"a\x1b[1;31mb\x1b[0mc", "abc"},
		"a colour in one character":   {"a\u009b31mb", "ab"},
		"a cleared screen":            {"a\x1b[2J\x1b[Hb", "ab"},
		"a private mode":              {"a\x1b[?1049hb", "ab"},
		"a link":                      {"a\x1b]8;;https://example.com\x1b\\b\x1b]8;;\x1b\\c", "abc"},
		"a window title":              {"a\x1b]0;title\ab", "ab"},
		"a window title in two forms": {"a\u009d0;title\u009cb", "ab"},
		// Without an end it must not take the rest of the text along.
		"a link that does not end":    {"a\x1b]8;;https://example.com", "a8;;https://example.com"},
		"a colour that does not end":  {"a\x1b[31", "a31"},
		"a reset":                     {"a\x1bcb", "ab"},
		"a character set":             {"a\x1b(0b", "ab"},
		"an escape at the end":        {"a\x1b", "a"},
		"a code inside of a code":     {"\x1b\x1b[31m[31mb", "[31mb"},
		"other control characters":    {"a\x00\a\b\x7f\u0080b", "ab"},
		"line breaks and tabs":        {"a\r\nb\tc\u2028d", "a  b c d"},
		"the direction of the text":   {"a\u202eb\u2066c\u2069", "abc"},
		"a joiner inside of an emoji": {"👩\u200d💻", "👩\u200d💻"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := table.Clean(tt.text)
			checkText(t, tt.want, got)
			if again := table.Clean(got); again != got {
				t.Errorf("a second time gives %q, want %q", again, got)
			}
		})
	}
}

// Every part of a table can have a text of someone else.
func TestPrintCleansEveryText(t *testing.T) {
	t.Parallel()
	const code = "\x1b[2J"
	got := render(t, table.Table{Header: []string{"A" + code}, Rows: [][]table.Cell{{{{Text: "b" + code, Link: "c" + code}}}}}, table.Format{Links: true})
	checkText(t, "A\n\x1b]8;;c\x1b\\b\x1b]8;;\x1b\\\n", got)
}

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, errors.New("the disk is full") }

func TestPrintSaysWhenItCannotWrite(t *testing.T) {
	t.Parallel()
	if err := (table.Table{Header: []string{"A"}}).Print(brokenWriter{}, table.Format{}); err == nil {
		t.Error("got no error")
	}
}

func TestPrintedWidthLeavesOutTheCodes(t *testing.T) {
	t.Parallel()
	row := table.Table{Header: []string{"A"}, Rows: [][]table.Cell{{{{Text: "日本 #7", Style: table.Linked, Link: "https://example.com/7"}}}}}
	for _, format := range []table.Format{{}, {Colours: true}, {Links: true}, {Colours: true, Links: true}} {
		var b strings.Builder
		if err := row.Print(&b, format); err != nil {
			t.Fatal(err)
		}
		for line := range strings.Lines(b.String()) {
			if got := table.PrintedWidth(strings.TrimSuffix(line, "\n")); got != 7 {
				t.Errorf("PrintedWidth(%q) = %d, want 7", line, got)
			}
		}
	}
}
