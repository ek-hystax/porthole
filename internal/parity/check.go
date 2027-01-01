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
type Tool func(ctx context.Context, args ...string) (Output, error)

// Output is what a tool printed.
type Output struct {
	Text   string // on stdout, which is compared
	Errors string // on stderr
}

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
	return func(ctx context.Context, args ...string) (Output, error) {
		cmd := exec.CommandContext(ctx, path, slices.Concat(first, args)...) //nolint:gosec // starting the given program is the purpose
		var errs strings.Builder
		cmd.Stderr = io.MultiWriter(stderr, &errs)
		out, err := cmd.Output()
		if err != nil {
			return Output{}, fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
		}
		return Output{Text: string(out), Errors: errs.String()}, nil
	}
}

// maxRetries is how often Check tries again when the live data changes.
const maxRetries = 3

// ErrMoving means that nothing was compared, because the live data changed
// during every try. It says nothing about Porthole.
var ErrMoving = errors.New("nothing was compared: gh-pr-tools never printed the same thing twice in a row")

// Check runs the old tool, the new one and the old one again, and compares the
// new output with the old. When the two old outputs differ, the live data
// changed, and it tries again. It also does so when only one tool knows the merge state
// of a PR. It tells logf about each retry.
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
		moved, err := c.compare(source{"the first run of gh-pr-tools", before.Text}, source{"the second run of gh-pr-tools", after.Text})
		if err != nil {
			return Result{}, err
		}
		if moved.Same() {
			result, err := c.compare(source{"gh-pr-tools", after.Text}, source{"porthole", output.Text}, allowedAfter(after.Errors, c.Allowed)...)
			// GitHub works out the merge state of a PR in the background, after someone has
			// asked for it. Until then it is "unknown". When it stays like this for one of
			// the tools only, they do differ.
			if err != nil || result.Same() || retries == maxRetries || !oneIsUnknown(c.mergeStates(after.Text), c.mergeStates(output.Text)) {
				return result, err
			}
			logf("Only one of the tools has a merge state that is unknown, so GitHub may still work it out")
		} else {
			// This is not the report of a Result, which would blame Porthole.
			logf("The two runs of gh-pr-tools differ, so the live data changed (-first +second):\n%s", moved.diff)
			if retries == maxRetries {
				return Result{}, ErrMoving
			}
		}
		logf("Trying again, %d of %d", retries+1, maxRetries)
		before = after // the next run of the new tool is between two old ones again
	}
}

// allowedAfter returns the allowances that count when gh-pr-tools has printed these errors.
func allowedAfter(errs string, allowed []Allowance) []Allowance {
	var counting []Allowance
	for _, a := range allowed {
		if strings.Contains(errs, a.OnlyAfter) {
			counting = append(counting, a)
		}
	}
	return counting
}

// source is an output and what an error calls the run it came from.
type source struct{ name, text string }

// mergeStates returns the merge state of each PR in the output, by the number or the link
// that the output has for the PR. An output without merge states has none.
func (c Case) mergeStates(output string) map[string]string {
	if c.Text {
		return mergeStatesInTable(output)
	}
	document, err := source{text: output}.decode()
	if err != nil {
		return nil
	}
	states := map[string]string{}
	for _, pr := range prs(document) {
		if state, ok := pr["mergeState"].(string); ok {
			states[prName(pr)] = state
		}
	}
	return states
}

// oneIsUnknown says whether there is a PR whose merge state only one of the tools knows.
func oneIsUnknown(older, newer map[string]string) bool {
	const unknown = "unknown"
	for pr, state := range older {
		if other, ok := newer[pr]; ok && (state == unknown) != (other == unknown) {
			return true
		}
	}
	return false
}

func (c Case) compare(older, newer source, allowed ...Allowance) (Result, error) {
	if c.Text {
		return CompareText(older.text, newer.text, allowed...), nil
	}
	return compareJSON(older, newer, allowed)
}
