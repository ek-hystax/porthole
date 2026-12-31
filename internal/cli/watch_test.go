package cli_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ek-hystax/porthole/internal/cli"
)

// watchConfig has no cache for the teams, so that every refresh sends the same requests.
const watchConfig = "preferences: {team_cache: 0, short_links: true}\n" + todoConfig

// refreshes is a fake GitHub for "todo --watch". Each refresh finds one PR, with the
// title that is next. An empty title is an outage.
func refreshes(titles ...string) *inTurn {
	var all inTurn
	for _, title := range titles {
		if title == "" {
			all = append(all, "")
			continue
		}
		all = append(all, searchAnswer(titledPR("401", title)), noTeams, `{"data": {"repository": {"pr401": `+noDetails+`}}}`)
	}
	return &all
}

// watching is a command that refreshes its table in the background. Stdout and stderr go
// to one place, as on a terminal. It has to be started in a synctest bubble, where the
// clock starts at midnight on 2000-01-01 and moves only when everything waits.
type watching struct {
	output lockedBuffer
	ctrlC  context.CancelFunc
	code   chan int
}

// lockedBuffer can be read while the command still runs.
type lockedBuffer struct {
	mu   sync.Mutex
	text strings.Builder
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.text.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.text.String()
}

// startWatching starts a command and waits until it has drawn its first table, or waits for
// something else.
func startWatching(t *testing.T, m *machine, args ...string) *watching {
	t.Helper()
	w := &watching{code: make(chan int, 1)}
	app := m.app(t, &w.output, &w.output)
	app.StopOnSignal = func(ctx context.Context) (context.Context, context.CancelFunc) {
		ctx, w.ctrlC = context.WithCancel(ctx)
		return ctx, w.ctrlC
	}
	go func() { w.code <- app.Run(t.Context(), append([]string{"prt"}, args...)) }()
	synctest.Wait()
	return w
}

// after lets time pass and returns the whole output until then.
func (w *watching) after(d time.Duration) string {
	time.Sleep(d)
	synctest.Wait()
	return w.output.String()
}

// A redraw is between start and end, so that the terminal shows all of it at once.
const start, end = "\x1b[?2026h\x1b[H", "\x1b[?2026l"

// screen is what a terminal shows of an output: the last redraw. TestRedraw checks the codes
// that clear what was there before.
func screen(t *testing.T, output string) string {
	t.Helper()
	_, last, found := strings.Cut(output[max(0, strings.LastIndex(output, start)):], start)
	last, ended := strings.CutSuffix(last, end)
	if !found || !ended {
		t.Fatalf("the output is not a whole redraw: %q", output)
	}
	return strings.NewReplacer("\x1b[K", "", "\x1b[J", "").Replace(last)
}

// restart is the end of what is below a table.
const restart = "A change of the config file counts when the watch is started again.\n"

// stop presses Ctrl-C and returns the exit code.
func (w *watching) stop(t *testing.T) int {
	t.Helper()
	if w.ctrlC == nil {
		t.Fatal("the command does not listen for Ctrl-C")
	}
	w.ctrlC()
	return <-w.code
}

func watchMachine(t *testing.T, config string, titles ...string) *machine {
	t.Helper()
	m := newMachine(t, config)
	m.http, m.terminal = refreshes(titles...), cli.Terminal{StdoutIsTTY: true, StderrIsTTY: true}
	return m
}

func TestWatchRefreshesTheTableOnEveryInterval(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		w := startWatching(t, watchMachine(t, watchConfig, "First", "Second", "Third", "Fourth"), "todo", "--watch", "-p", "backend")
		check := func(title, updated string) {
			t.Helper()
			got := screen(t, w.output.String())
			if !strings.HasPrefix(got, "Every 5m: prt todo --profile backend (Ctrl-C to stop)\nLast updated: 2000-01-01 "+updated+"\n\n") {
				t.Errorf("the screen starts with %.120q, want the interval, the command and the time %s", got, updated)
			}
			if !strings.Contains(got, "TITLE") || !strings.Contains(got, title) || strings.Count(got, "#401") != 1 {
				t.Errorf("the screen shows %q, want the table with %s", got, title)
			}
		}
		check("First", "00:00:00")
		w.after(5*time.Minute - time.Second)
		check("First", "00:00:00")
		w.after(time.Second)
		check("Second", "00:05:00")
		w.after(5 * time.Minute)
		check("Third", "00:10:00")
		w.after(5 * time.Minute)
		check("Fourth", "00:15:00")
		if code := w.stop(t); code != 0 {
			t.Errorf("exit code = %d, want 0", code)
		}
	})
}

// The table stays with the time of its own update, which shows that it is old.
func TestWatchKeepsTheLastTableWhenARefreshFails(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		m := watchMachine(t, watchConfig, "First", "", "", "Fourth")
		w := startWatching(t, m, "todo", "--watch=10m", "-p", "backend")
		first := screen(t, w.output.String())
		const outage = `
prt: GitHub answered with 502 Bad Gateway
The refresh at %s failed. The table is from the last one that worked. The next try is in 10m.
` + restart
		w.after(time.Second)
		for _, failedAt := range []string{"00:10:00", "00:20:00"} {
			want := first + strings.Replace(outage, "%s", failedAt, 1)
			if got := screen(t, w.after(10*time.Minute)); got != want {
				t.Errorf("the screen shows\n%q, want\n%q", got, want)
			}
		}
		got := screen(t, w.after(10*time.Minute))
		if !strings.Contains(got, "Last updated: 2000-01-01 00:30:00") || !strings.Contains(got, "Fourth") || strings.Contains(got, "failed") {
			t.Errorf("the screen shows %q, want the new table and no failure", got)
		}
		w.stop(t)
	})
}

// There is no table to go back to, and the command line itself can be wrong.
func TestWatchEndsWhenTheFirstRefreshFails(t *testing.T) {
	t.Parallel()
	got := watchMachine(t, watchConfig, "").run(t, "todo", "--watch", "-p", "backend")
	if want := (result{1, "", "prt: GitHub answered with 502 Bad Gateway\n"}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

// Above the table, the next redraw or a long table would take them away. They belong to
// the table, so they stay when a later refresh fails.
func TestWatchShowsWarningsBelowTheTable(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		m := watchMachine(t, watchConfig)
		m.http = &inTurn{searchAnswer(titledPR("401", "First")), noTeams, "", ""} // no threads, then an outage
		w := startWatching(t, m, "todo", "--watch", "-p", "backend")
		const warning = "\n\nprt: warning: the review threads and viewed files are missing: GitHub answered with 502 Bad Gateway\n"
		if got := screen(t, w.output.String()); !strings.HasSuffix(got, warning+restart) || strings.Count(got, "warning") != 1 {
			t.Errorf("the screen shows %q, want the warning at its end", got)
		}
		if got := screen(t, w.after(6*time.Minute)); !strings.Contains(got, warning+"\nprt: GitHub answered with 502 Bad Gateway\nThe refresh at 00:05:00 failed.") || strings.Count(got, restart) != 1 {
			t.Errorf("the screen shows %q, want the warning, the failure, and once how to use a changed config file", got)
		}
		w.stop(t)
	})
}

// A warning in a file has to be there once. Nothing clears it.
func TestWatchDoesNotRepeatWarningsInAFile(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		m := watchMachine(t, watchConfig)
		m.http = &inTurn{searchAnswer(titledPR("401", "First")), noTeams, "", "", ""} // no threads, then two outages
		m.terminal.StderrIsTTY = false
		var stdout, stderr lockedBuffer
		app := m.app(t, &stdout, &stderr)
		ctx, cancel := context.WithCancel(t.Context())
		code := make(chan int, 1)
		go func() { code <- app.Run(ctx, []string{"prt", "todo", "--watch", "-p", "backend"}) }()
		time.Sleep(11 * time.Minute)
		synctest.Wait()
		cancel()
		<-code
		const failure = "\nprt: GitHub answered with 502 Bad Gateway\nThe refresh at %s failed. The table is from the last one that worked. The next try is in 5m.\n" + restart
		want := "\nprt: warning: the review threads and viewed files are missing: GitHub answered with 502 Bad Gateway\n" + restart +
			strings.Replace(failure, "%s", "00:05:00", 1) + strings.Replace(failure, "%s", "00:10:00", 1)
		if got := stderr.String(); got != want {
			t.Errorf("stderr = %q, want %q", got, want)
		}
	})
}

// GitHub may block a program that goes on when it is told to wait. That can come with a
// failure, or with a table that lacks something.
func TestWatchWaitsAsLongAsGitHubAsks(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		before []string // the answers of the refresh that is told to wait, before that
		want   string
	}{
		"a refresh that fails": {nil, "\nprt: GitHub's rate limit is reached. Try again in 10m0s\nThe refresh at 00:00:10 failed. The table is from the last one that worked. The next try is in 10m.\n" + restart},
		"a table without threads": {
			[]string{searchAnswer(titledPR("401", "Second")), noTeams},
			"GitHub's rate limit is reached. Try again in 10m0s\nGitHub asks to wait, so the next refresh is in 10m.\n" + restart,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				m := watchMachine(t, watchConfig)
				answers := refreshes("First")
				var requests atomic.Int32
				*answers = append(*answers, tt.before...)
				m.http = roundTrip(func(req *http.Request) (*http.Response, error) {
					requests.Add(1)
					if len(*answers) > 0 {
						return answers.RoundTrip(req)
					}
					*answers = *refreshes("Third", "Fourth")
					defer req.Body.Close()
					return &http.Response{StatusCode: http.StatusForbidden, Header: http.Header{"Retry-After": {"600"}}, Body: http.NoBody, Request: req}, nil
				})
				w := startWatching(t, m, "todo", "--watch=10s", "-p", "backend")
				if got := screen(t, w.after(11*time.Second)); !strings.HasSuffix(got, tt.want) {
					t.Errorf("the screen shows %q, want it to end with %q", got, tt.want)
				}
				told := requests.Load()
				w.after(10*time.Minute - 2*time.Second)
				if sent := requests.Load() - told; sent != 0 {
					t.Errorf("%d requests were sent before the wait was over", sent)
				}
				if got := screen(t, w.after(time.Second)); !strings.Contains(got, "Third") || strings.Contains(got, "asks to wait") {
					t.Errorf("the screen shows %q, want the next table right after the wait", got)
				}
				if got := screen(t, w.after(10*time.Second)); !strings.Contains(got, "Fourth") {
					t.Errorf("the screen shows %q, want the usual interval again", got)
				}
				w.stop(t)
			})
		})
	}
}

// Ctrl-C can come at any time. Nothing is printed about it, and a half-done refresh does
// not replace the table.
func TestCtrlCDuringARefresh(t *testing.T) {
	t.Parallel()
	for name, titles := range map[string][]string{"the first": nil, "a later one": {"First"}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				m := watchMachine(t, watchConfig)
				answers := refreshes(titles...)
				m.http = roundTrip(func(req *http.Request) (*http.Response, error) {
					if len(*answers) > 0 {
						return answers.RoundTrip(req)
					}
					<-req.Context().Done() // GitHub does not answer
					return nil, req.Context().Err()
				})
				w := startWatching(t, m, "todo", "--watch", "-p", "backend")
				before := ""
				if len(titles) > 0 {
					before = w.after(5 * time.Minute)
				}
				want := before + "\n" // or the prompt is behind the "^C" of the terminal
				pressed := time.Now()
				if code := w.stop(t); code != 0 || w.output.String() != want {
					t.Errorf("exit code = %d, output = %q, want 0 and %q", code, w.output.String(), want)
				}
				if waited := time.Since(pressed); waited != 0 {
					t.Errorf("the command ended after %s, want at once", waited)
				}
			})
		})
	}
}

// Nothing takes the last table away here, so a failure does not print it again.
func TestWatchPrintsEachRefreshBelowTheLastWithoutARedraw(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		terminal cli.Terminal
		term     string
	}{
		"a pipe":                  {cli.Terminal{StdinIsTTY: true}, "xterm"},
		"a console without codes": {cli.Terminal{StdoutIsTTY: true, StdoutIsPlain: true, StdoutRows: 40}, ""},
		"TERM is dumb":            {cli.Terminal{StdoutIsTTY: true, StdoutRows: 40}, "dumb"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				m := watchMachine(t, watchConfig, "First", "", "Third")
				m.terminal, m.env["TERM"] = tt.terminal, tt.term
				w := startWatching(t, m, "todo", "-w", "-p", "backend")
				got := w.after(10 * time.Minute)
				w.stop(t)
				if strings.Contains(got, "\x1b") {
					t.Errorf("the output has a code: %q", got)
				}
				var lines []string
				for line := range strings.Lines(got) {
					line, _, _ = strings.Cut(strings.TrimSpace(line), "  ") // the first cell of a row
					lines = append(lines, line)
				}
				check(t, "lines", []string{
					"Every 5m: prt todo --profile backend (Ctrl-C to stop)", "Last updated: 2000-01-01 00:00:00", "", "TITLE", "First",
					"", "prt: GitHub answered with 502 Bad Gateway", "The refresh at 00:05:00 failed. The table is from the last one that worked. The next try is in 5m.",
					strings.TrimSpace(restart),
					"", "Every 5m: prt todo --profile backend (Ctrl-C to stop)", "Last updated: 2000-01-01 00:10:00", "", "TITLE", "Third",
				}, lines)
			})
		})
	}
}

// What the terminal showed before is moved up, where the user can scroll to it. The
// redraw would clear it.
func TestWatchKeepsWhatWasOnTheScreen(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		m := watchMachine(t, watchConfig, "First", "Second")
		m.terminal.StdoutRows = 3
		w := startWatching(t, m, "todo", "-w", "-p", "backend")
		got := w.after(5 * time.Minute)
		if !strings.HasPrefix(got, "\n\n\n"+start) || strings.Count(got, "\n\n\n") != 1 {
			t.Errorf("output = %q, want one empty line for each row of the screen, once", got)
		}
		w.stop(t)
	})
}

func TestCtrlCBetweenTwoRefreshes(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		w := startWatching(t, watchMachine(t, watchConfig, "First"), "todo", "--watch", "-p", "backend")
		want := w.after(time.Minute) + "\n"
		if code := w.stop(t); code != 0 || w.output.String() != want {
			t.Errorf("exit code = %d, output = %q, want 0 and %q", code, w.output.String(), want)
		}
	})
}

// The terminal sends Ctrl-C to gh too, which can fail before this program knows why.
func TestCtrlCThatStopsGhFirst(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		m := watchMachine(t, strings.Replace(watchConfig, "github: {token: fake-config-token}", "", 1))
		w := &watching{code: make(chan int, 1)}
		app := m.app(t, &w.output, &w.output)
		app.StopOnSignal = func(ctx context.Context) (context.Context, context.CancelFunc) {
			ctx, w.ctrlC = context.WithCancel(ctx)
			return ctx, w.ctrlC
		}
		app.GHToken = func(context.Context, string) (string, error) {
			time.AfterFunc(time.Millisecond, w.ctrlC)
			return "", errors.New("gh was interrupted")
		}
		if code := app.Run(t.Context(), []string{"prt", "todo", "--watch", "-p", "backend"}); code != 0 || w.output.String() != "\n" {
			t.Errorf("exit code = %d, output = %q, want 0 and an empty line", code, w.output.String())
		}
	})
}

type brokenPipe struct{}

func (brokenPipe) Write([]byte) (int, error) { return 0, errors.New("nobody reads this") }

func TestWatchEndsWhenItCannotPrint(t *testing.T) {
	t.Parallel()
	for name, terminal := range map[string]cli.Terminal{"a pipe": {}, "a terminal": {StdoutIsTTY: true}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := watchMachine(t, watchConfig, "First")
			m.terminal = terminal
			var stderr strings.Builder
			app := m.app(t, brokenPipe{}, &stderr)
			code := app.Run(t.Context(), []string{"prt", "todo", "--watch", "-p", "backend"})
			if want := "prt: print the table: nobody reads this\n"; code != 1 || stderr.String() != want {
				t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr.String(), want)
			}
		})
	}
}

func TestTheIntervalOfAWatch(t *testing.T) {
	t.Parallel()
	const preference = "20m"
	for name, tt := range map[string]struct {
		args []string
		want string
	}{
		"--watch":                     {[]string{"--watch"}, preference},
		"--watch=10m":                 {[]string{"--watch=10m"}, "10m"},
		"--watch 10m":                 {[]string{"--watch", "10m"}, "10m"},
		"-w":                          {[]string{"-w"}, preference},
		"-w=10m":                      {[]string{"-w=10m"}, "10m"},
		"-w 10m":                      {[]string{"-w", "10m"}, "10m"},
		"--watch 90":                  {[]string{"--watch", "90"}, "1m30s"},
		"--watch=90":                  {[]string{"--watch=90"}, "1m30s"},
		"-w 1h30m":                    {[]string{"-w", "1h30m"}, "1h30m"},
		"the shortest":                {[]string{"--watch=10s"}, "10s"},
		"before another flag":         {[]string{"--watch", "--short-labels"}, preference},
		"together with another flag":  {[]string{"-Sw", "10m"}, "10m"},
		"given twice, once without":   {[]string{"--watch=10m", "--watch"}, "10m"},
		"between other flags":         {[]string{"-S", "-w", "10m", "-s"}, "10m"},
		"before the flags of the app": {[]string{"--watch", "10m", "--profile=backend"}, "10m"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				interval, err := time.ParseDuration(tt.want)
				if err != nil {
					t.Fatal(err)
				}
				config := "preferences: {team_cache: 0, watch_interval: " + preference + "}\n" + todoConfig
				w := startWatching(t, watchMachine(t, config, "First", "Second"), append([]string{"todo", "-p", "backend"}, tt.args...)...)
				if got := screen(t, w.after(interval-time.Second)); !strings.Contains(got, "First") || !strings.HasPrefix(got, "Every "+tt.want+": ") {
					t.Errorf("the screen shows %q, want the first table and an interval of %s", got, tt.want)
				}
				if got := screen(t, w.after(time.Second)); !strings.Contains(got, "Second") {
					t.Errorf("the screen shows %q, want the second table", got)
				}
				w.stop(t)
			})
		})
	}
}

// The flags can also be before the name of the command, which is no interval, and which the
// value of another flag does not hide.
func TestWatchBeforeTheCommand(t *testing.T) {
	t.Parallel()
	for args, want := range map[string]string{
		"--long --watch todo -p backend": "Every 5m: prt todo --long --profile backend (",
		"-p backend -lw todo":            "Every 5m: prt todo --long --profile backend (",
		"-p backend --watch 10m todo":    "Every 10m: prt todo --profile backend (",
	} {
		t.Run(args, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				w := startWatching(t, watchMachine(t, watchConfig, "First"), strings.Fields(args)...)
				if got := screen(t, w.output.String()); !strings.HasPrefix(got, want) {
					t.Errorf("the screen shows %q, want it to start with %q", got, want)
				}
				w.stop(t)
			})
		})
	}
	t.Run("a forgotten profile", func(t *testing.T) {
		t.Parallel()
		got := newMachine(t, todoConfig).run(t, "-p", "-w", "todo")
		if want := `no profile is named "-w"`; got.code != 1 || got.stdout != "" || !strings.Contains(got.stderr, want) {
			t.Errorf("got %+v, want exit code 1 and an error with %q", got, want)
		}
	})
}

func TestAnInvalidIntervalShowsTheAcceptedForms(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{
		{"--watch=soon"},
		{"--watch", "soon"},
		{"-w", "soon"},
		{"--watch="},
		{"--watch", ""},
		{"--watch=5x"},
		{"--watch=0"},
		{"--watch", "0"},
		{"--watch=-5m"},
		{"--watch", "-5m"},
		{"--watch", "-1"},
		{"-w", "-5m"},
		{"--watch", "todo"},
		{"--watch=1ms"},
		{"--watch=9s"},
		{"--watch", "9"},
		{"--watch=99999999999999999999"},
		{"--watch=9999999999999h"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			t.Parallel()
			got := newMachine(t, todoConfig).run(t, append([]string{"todo", "-p", "backend"}, args...)...)
			want := `for "-w, --watch" flag: use an interval of 10s or longer, such as 30s, 5m or 1h30m, or a number of seconds, as in --watch=90` + "\n"
			if got.code != 1 || got.stdout != "" || !strings.HasSuffix(got.stderr, want) {
				t.Errorf("got %+v, want exit code 1 and an error that ends with %q", got, want)
			}
		})
	}
}

func TestTheHelpShowsHowToWatch(t *testing.T) {
	t.Parallel()
	got := run(t, "prt", "todo", "--help")
	if !strings.Contains(got.stdout, "-w, --watch[=INTERVAL] ") || strings.Contains(got.stdout, "(default") {
		t.Errorf("the help is\n%s\nwant --watch with an interval that can be left out", got.stdout)
	}
}

// The line above the table says what it shows, and how often it is refreshed.
func TestWatchShowsItsFlags(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		m := watchMachine(t, watchConfig, "First").inCheckout(t, "yourorg/backend")
		w := startWatching(t, m, "todo", "-Sdw", "10m", "--short-links=false")
		if got, want := screen(t, w.output.String()), "Every 10m: prt todo --include-drafts --short-labels --short-links=false (Ctrl-C to stop)\n"; !strings.HasPrefix(got, want) {
			t.Errorf("the screen shows %q, want it to start with %q", got, want)
		}
		w.stop(t)
	})
}
