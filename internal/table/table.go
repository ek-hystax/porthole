// Package table prints rows of cells in columns, with colours and links. It measures
// the text of a cell and adds the codes only when it prints, so that a colour never
// changes a width.
package table

import (
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/mattn/go-runewidth"
)

// Table is a header and the rows below it. Every row has one cell for each title in
// the header.
type Table struct {
	Header []string
	Rows   [][]Cell
}

// Cell is a text in one or more parts.
type Cell []Span

// Span is a part of a cell that looks the same all over. Other people can have
// written the text and the link. What could control the terminal is taken out of both.
type Span struct {
	Text  string
	Style Style
	Link  string // the address to open, or empty
}

// Style is the look of a text, as the numbers of its escape code.
type Style string

// The styles.
const (
	Plain   Style = ""
	Dim     Style = "2"
	Red     Style = "31"
	Green   Style = "32"
	Yellow  Style = "33"
	Cyan    Style = "36"
	BoldRed Style = "1;31"
	// Linked is for the text of a link, because terminals do not mark one.
	Linked Style = "4;36"
)

// Text returns a cell with one part.
func Text(style Style, text string) Cell { return Cell{{Text: text, Style: style}} }

// Format says which codes the output may have. The zero value is plain text.
type Format struct {
	Colours bool
	Links   bool
}

// gap is between two columns.
const gap = "  "

// Print writes the table. Each cell is as wide as the widest of its column, also the
// last one of a line, as in gh-pr-tools.
func (t Table) Print(w io.Writer, format Format) error {
	header := make([]string, len(t.Header))
	widths := make([]int, len(t.Header))
	for i, title := range t.Header {
		header[i] = Clean(title)
		widths[i] = width(header[i])
	}
	rows := make([][]Cell, len(t.Rows))
	for i, row := range t.Rows {
		rows[i] = make([]Cell, len(row))
		for j, cell := range row {
			rows[i][j] = cell.clean()
			widths[j] = max(widths[j], rows[i][j].width())
		}
	}
	for i, title := range header {
		header[i] = title + padding(widths[i]-width(title))
	}
	var b strings.Builder
	Span{Text: strings.Join(header, gap), Style: Dim}.print(&b, format)
	b.WriteByte('\n')
	for _, row := range rows {
		for i, cell := range row {
			if i > 0 {
				b.WriteString(gap)
			}
			for _, span := range cell {
				span.print(&b, format)
			}
			b.WriteString(padding(widths[i] - cell.width()))
		}
		b.WriteByte('\n')
	}
	if _, err := io.WriteString(w, b.String()); err != nil {
		return fmt.Errorf("print the table: %w", err)
	}
	return nil
}

func padding(width int) string { return strings.Repeat(" ", width) }

func (c Cell) clean() Cell {
	clean := make(Cell, len(c))
	for i, span := range c {
		clean[i] = Span{Text: Clean(span.Text), Style: span.Style, Link: Clean(span.Link)}
	}
	return clean
}

func (c Cell) width() int {
	total := 0
	for _, span := range c {
		total += width(span.Text)
	}
	return total
}

func (s Span) print(b *strings.Builder, format Format) {
	text := s.Text
	if format.Colours && s.Style != Plain {
		text = "\x1b[" + string(s.Style) + "m" + text + "\x1b[0m"
	}
	if format.Links && s.Link != "" {
		text = "\x1b]8;;" + s.Link + "\x1b\\" + text + "\x1b]8;;\x1b\\"
	}
	b.WriteString(text)
}

// codes are those that print adds to a text.
var codes = regexp.MustCompile(`\x1b\[[0-9;]*m|\x1b\]8;;[^\x1b]*\x1b\\`)

// PrintedWidth is how many cells of a terminal a printed line takes. Its colours and links
// take none.
func PrintedWidth(line string) int { return width(codes.ReplaceAllString(line, "")) }

// The condition is fixed. The default one of the library depends on the environment.
var widthRules = &runewidth.Condition{StrictEmojiNeutral: true}

// width is how many cells of a terminal a text takes. A wide character or an emoji
// takes two, however many characters the emoji is made of.
func width(text string) int { return widthRules.StringWidth(text) }
