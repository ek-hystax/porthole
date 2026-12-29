package parity_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ek-hystax/porthole/internal/cli"
	"github.com/ek-hystax/porthole/internal/parity"
	"github.com/ek-hystax/porthole/internal/replay"
)

// script is a tool that prints one output after the other. It fails the test
// when it runs once more.
func script(t *testing.T, outputs ...string) parity.Tool {
	t.Helper()
	return func(_ context.Context, args ...string) (string, error) {
		if want := []string{"todo", "--json"}; !slices.Equal(args, want) {
			t.Errorf("args = %q, want %q", args, want)
		}
		if len(outputs) == 0 {
			t.Fatal("a tool ran too often")
		}
		output := outputs[0]
		outputs = outputs[1:]
		return output, nil
	}
}

// traced adds the name of the tool to calls each time it runs.
func traced(calls *[]string, name string, tool parity.Tool) parity.Tool {
	return func(ctx context.Context, args ...string) (string, error) {
		*calls = append(*calls, name)
		return tool(ctx, args...)
	}
}

func TestCheck(t *testing.T) {
	t.Parallel()
	doc := func(second int, title string) string {
		return fmt.Sprintf(`{"generatedAt": "2026-12-01T09:00:0%dZ", "prs": [{"number": 1, "title": %q}]}`, second, title)
	}
	tests := map[string]struct {
		old, new []string
		same     bool
		err      error
		retries  int
	}{
		"both old runs agree with the new one": {
			old: []string{doc(1, "One"), doc(3, "One")}, new: []string{doc(2, "One")}, same: true,
		},
		"both old runs agree and the new one differs": {
			old: []string{doc(1, "One"), doc(3, "One")}, new: []string{doc(2, "Two")},
		},
		// The new run has the old title, so a comparison with it would fail.
		"the data moves once": {
			old: []string{doc(1, "One"), doc(3, "Two"), doc(5, "Two")}, new: []string{doc(2, "One"), doc(4, "Two")},
			same: true, retries: 1,
		},
		"the data moves three times": {
			old: []string{doc(1, "One"), doc(3, "Two"), doc(5, "Three"), doc(7, "Four"), doc(9, "Four")},
			new: []string{doc(2, "One"), doc(4, "Two"), doc(6, "Three"), doc(8, "Four")}, same: true, retries: 3,
		},
		"the data never stops moving": {
			old: []string{doc(1, "One"), doc(3, "Two"), doc(5, "Three"), doc(7, "Four"), doc(9, "Five")},
			new: []string{doc(2, ""), doc(4, ""), doc(6, ""), doc(8, "")}, err: parity.ErrMoving, retries: 3,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var log strings.Builder
			var calls []string
			got, err := parity.Check(t.Context(), parity.Case{Args: []string{"todo", "--json"}},
				traced(&calls, "old", script(t, tt.old...)), traced(&calls, "new", script(t, tt.new...)),
				func(format string, args ...any) { fmt.Fprintf(&log, format+"\n", args...) })
			if !errors.Is(err, tt.err) || err == nil && got.Same() != tt.same {
				t.Errorf("got the report %q and the error %v, want same = %v and the error %v", got, err, tt.same, tt.err)
			}
			if retries := strings.Count(log.String(), "Trying again"); retries != tt.retries {
				t.Errorf("the log speaks of %d retries, want %d:\n%s", retries, tt.retries, log.String())
			}
			// Each run of the new tool has to be between two of the old one.
			if want := "old" + strings.Repeat(" new old", tt.retries+1); strings.Join(calls, " ") != want {
				t.Errorf("the tools ran in the order %q, want %q", calls, want)
			}
			moves := tt.retries
			if tt.err != nil {
				moves++ // the last try, which has no retry after it
			}
			if got := strings.Count(log.String(), "The two runs of gh-pr-tools differ"); got != moves {
				t.Errorf("the log says %d times that the data changed, want %d:\n%s", got, moves, log.String())
			}
			if moves > 0 && !strings.Contains(log.String(), `"Two"`) {
				t.Errorf("the log does not show what changed:\n%s", log.String())
			}
		})
	}
}

// An allowed difference between the tools is no excuse for a difference between
// two runs of the old one.
func TestCheckAllowsNothingBetweenTheOldRuns(t *testing.T) {
	t.Parallel()
	const (
		found  = `{"prs": [{"number": 1, "threads": [], "threadsTruncated": false}]}`
		failed = `{"prs": [{"number": 1, "threads": null, "threadsTruncated": false}]}`
	)
	var calls []string
	got, err := parity.Check(t.Context(), todoCase(t),
		traced(&calls, "old", script(t, found, failed, failed)), traced(&calls, "new", script(t, failed, failed)), t.Logf)
	if err != nil || got.String() != "same" {
		t.Errorf("got the report %q and the error %v, want same after a retry", got, err)
	}
	if want := []string{"old", "new", "old", "new", "old"}; !slices.Equal(calls, want) {
		t.Errorf("the tools ran in the order %q, want %q, with a retry", calls, want)
	}
}

// The error must not blame the wrong tool.
func TestCheckNamesTheToolThatPrintedNoDocument(t *testing.T) {
	t.Parallel()
	const document = `{"prs": []}`
	tests := map[string]struct {
		old  []string
		new  string
		want string
	}{
		"gh-pr-tools, the first time":  {[]string{"", document}, document, "the first run of gh-pr-tools"},
		"gh-pr-tools, the second time": {[]string{document, ""}, document, "the second run of gh-pr-tools"},
		"porthole":                     {[]string{document, document}, "", "porthole"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := parity.Check(t.Context(), todoCase(t), script(t, tt.old...), script(t, tt.new), t.Logf)
			if err == nil || !strings.HasPrefix(err.Error(), tt.want+" printed no JSON document") {
				t.Errorf("got the error %v, want it to start with %q", err, tt.want)
			}
		})
	}
}

func TestCheckComparesText(t *testing.T) {
	t.Parallel()
	got, err := parity.Check(t.Context(), parity.Case{Args: []string{"todo", "--json"}, Text: true},
		script(t, "\x1b[2mPR\x1b[0m\n", "PR\n"), script(t, "PR\n"), t.Logf)
	if err != nil || got.String() != "same" {
		t.Errorf("got the report %q and the error %v, want same", got, err)
	}
}

// The programs that TestMain can be. The test binary starts itself as one of
// them. main_test.go does it with testscript.Main, which puts the fake gh on
// PATH. Here that would hide the real gh from TestParity.
const (
	fakeProgram  = "PORTHOLE_TEST_FAKE_PROGRAM"
	fakeGh       = "gh"
	fakePorthole = "porthole"
)

func TestMain(m *testing.M) {
	switch os.Getenv(fakeProgram) {
	case fakeGh:
		os.Exit(runFakeGh(os.Args[1:]))
	case fakePorthole:
		os.Exit(runPorthole(os.Args))
	}
	os.Exit(m.Run())
}

var cliTestdata = filepath.Join("..", "cli", "testdata")

// runFakeGh prints the stored document of gh-pr-tools, with a list of threads in
// place of the failed lookup.
func runFakeGh(args []string) int {
	if want := []string{"pr-tools", "--profile", "backend", "todo", "--json"}; !slices.Equal(args, want) {
		fmt.Fprintf(os.Stderr, "unexpected arguments: %q\n", args)
		return 1
	}
	document, err := os.ReadFile(filepath.Join(cliTestdata, "golden", "todo.json"))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	withThreads := strings.ReplaceAll(string(document), `"threads": null`, `"threads": []`)
	if withThreads == string(document) {
		fmt.Fprintln(os.Stderr, "the stored document has no failed lookup to replace")
		return 1
	}
	fmt.Print(withThreads)
	return 0
}

// runPorthole is the program with recorded answers of GitHub.
func runPorthole(args []string) int {
	transport, err := replay.Load(filepath.Join(cliTestdata, "recordings", "todo"))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	app := cli.App{
		Stdin: strings.NewReader(""), Stdout: os.Stdout, Stderr: os.Stderr,
		HTTP: transport, Now: time.Now, Getenv: os.Getenv,
	}
	return app.Run(context.Background(), args)
}

// This is TestParity with a fake gh and a fake network.
func TestCheckRunsBothPrograms(t *testing.T) {
	config := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(config, []byte("github: {token: fake-config-token}\nprofiles: {backend: {repo: yourorg/backend, approval_threshold: 2}}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PORTHOLE_CONFIG", config)
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	as := func(program string, tool parity.Tool) parity.Tool {
		return func(ctx context.Context, args ...string) (string, error) {
			t.Setenv(fakeProgram, program)
			return tool(ctx, args...)
		}
	}
	oldTool := as(fakeGh, parity.GhPrTools(self, "backend", &stderr))
	newTool := as(fakePorthole, parity.Porthole(self, "backend", &stderr))

	got, err := parity.Check(t.Context(), todoCase(t), oldTool, newTool, t.Logf)
	want := "same, apart from what is allowed:\n" +
		"- review threads, until ticket 06. Porthole does not look them up yet: #101, #102, #103, #104, #106, #107"
	if err != nil || got.String() != want || stderr.String() != "" {
		t.Errorf("got %v, stderr %q and the report\n%s\nwant\n%s", err, stderr.String(), got, want)
	}

	// What a failed program says goes to the log, and the error says which it was.
	_, err = parity.Check(t.Context(), parity.Case{Args: []string{"nope"}}, oldTool, newTool, t.Logf)
	if err == nil || !strings.Contains(err.Error(), "gh-pr-tools nope") || !strings.Contains(stderr.String(), "unexpected arguments") {
		t.Errorf("got %v and stderr %q, want an error about gh-pr-tools", err, stderr.String())
	}
	_, err = newTool(t.Context(), "nope")
	if err == nil || !strings.Contains(err.Error(), "porthole nope") || !strings.Contains(stderr.String(), "unknown command") {
		t.Errorf("got %v and stderr %q, want an error about porthole", err, stderr.String())
	}
}
