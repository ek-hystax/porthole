package parity

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"slices"
	"strings"
)

// Tool runs one of the two tools with the arguments of a case and returns what
// it printed.
type Tool func(ctx context.Context, args ...string) (string, error)

// GhPrTools is the old tool, which gh runs as an extension. gh is the path of
// gh, and the errors that the tool prints go to stderr.
func GhPrTools(gh, profile string, stderr io.Writer) Tool {
	return program("gh-pr-tools", stderr, gh, "pr-tools", "--profile", profile)
}

// Porthole is the new tool. binary is its path.
func Porthole(binary, profile string, stderr io.Writer) Tool {
	return program("porthole", stderr, binary, "--profile", profile)
}

func program(name string, stderr io.Writer, path string, first ...string) Tool {
	return func(ctx context.Context, args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, path, slices.Concat(first, args)...) //nolint:gosec // starting the given program is the purpose
		cmd.Stderr = stderr
		out, err := cmd.Output()
		if err != nil {
			return "", fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
		}
		return string(out), nil
	}
}

// maxRetries is how often Check tries again when the live data changes.
const maxRetries = 3

// ErrMoving means that nothing was compared, because the live data changed
// during every try. It says nothing about Porthole.
var ErrMoving = errors.New("nothing was compared: gh-pr-tools never printed the same thing twice in a row")

// Check runs the old tool, the new one and the old one again, and compares the
// new output with the old. When the two old outputs differ, the live data
// changed, and it tries again. It tells logf about each retry.
func Check(ctx context.Context, c Case, oldTool, newTool Tool, logf func(format string, args ...any)) (Result, error) {
	before, err := oldTool(ctx, c.Args...)
	if err != nil {
		return Result{}, err
	}
	for retries := 0; ; retries++ {
		output, err := newTool(ctx, c.Args...)
		if err != nil {
			return Result{}, err
		}
		after, err := oldTool(ctx, c.Args...)
		if err != nil {
			return Result{}, err
		}
		moved, err := c.compare(source{"the first run of gh-pr-tools", before}, source{"the second run of gh-pr-tools", after})
		if err != nil {
			return Result{}, err
		}
		if moved.Same() {
			return c.compare(source{"gh-pr-tools", after}, source{"porthole", output}, c.Allowed...)
		}
		// This is not the report of a Result, which would blame Porthole.
		logf("The two runs of gh-pr-tools differ, so the live data changed (-first +second):\n%s", moved.diff)
		if retries == maxRetries {
			return Result{}, ErrMoving
		}
		logf("Trying again, %d of %d", retries+1, maxRetries)
		before = after // the next run of the new tool is between two old ones again
	}
}

// source is an output and what an error calls the run it came from.
type source struct{ name, text string }

func (c Case) compare(older, newer source, allowed ...Allowance) (Result, error) {
	if c.Text {
		return CompareText(older.text, newer.text, allowed...), nil
	}
	return compareJSON(older, newer, allowed)
}
