package table

import (
	"fmt"
	"io"
	"strings"
)

// PrintLine writes the cell on a line of its own, for text above or below a table.
func (c Cell) PrintLine(w io.Writer, format Format) error {
	var b strings.Builder
	for _, span := range c.clean() {
		span.print(&b, format)
	}
	b.WriteByte('\n')
	if _, err := io.WriteString(w, b.String()); err != nil {
		return fmt.Errorf("print the line: %w", err)
	}
	return nil
}
