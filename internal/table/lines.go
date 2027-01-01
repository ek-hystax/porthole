package table

import (
	"fmt"
	"io"
	"strings"
)

// PrintLines writes each cell on a line of its own, for a text that is no table. As in a
// table, what could control the terminal is taken out.
func PrintLines(w io.Writer, format Format, lines []Cell) error {
	var b strings.Builder
	for _, line := range lines {
		for _, span := range line.clean() {
			span.print(&b, format)
		}
		b.WriteByte('\n')
	}
	if _, err := io.WriteString(w, b.String()); err != nil {
		return fmt.Errorf("print the text: %w", err)
	}
	return nil
}

// Padding returns a function that gives the spaces after one of these texts, so that what
// follows is in one column.
func Padding(texts []string) func(text string) Span {
	widest := 0
	for _, text := range texts {
		widest = max(widest, width(Clean(text)))
	}
	return func(text string) Span { return Span{Text: padding(widest - width(Clean(text)))} }
}
