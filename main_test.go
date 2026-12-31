package main

import (
	"bufio"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/rogpeppe/go-internal/testscript"

	"github.com/ek-hystax/porthole/internal/cli"
	"github.com/ek-hystax/porthole/internal/replay"
)

// TestMain lets the scripts start this program under both of its names, and a
// fake gh, which hides the real one.
func TestMain(m *testing.M) {
	testscript.Main(m, map[string]func(){
		"porthole": offlineMain,
		"prt":      offlineMain,
		"gh":       fakeGH,
	})
}

// offlineMain is main without the network. Every request fails, unless a script names
// a directory with recordings.
func offlineMain() {
	if os.Getenv("GITHUB_HANGS") != "" {
		os.Exit(run(hangingTransport{}))
	}
	transport := &replay.Transport{}
	if dir := os.Getenv("RECORDINGS"); dir != "" {
		var err error
		if transport, err = replay.Load(dir); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	os.Exit(run(transport))
}

// hangingTransport never answers, not even when the request is stopped.
type hangingTransport struct{}

func (hangingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	fmt.Println("waiting")
	select {}
}

// fakeGH does what "gh auth token" does. FAKE_GH_TOKENS holds the accounts it is
// logged in to, as "login=token" separated by spaces. The first is the active
// one. The messages and exit codes are those of gh 2.96. With FAKE_GH_FAILURE it
// fails with that message, after it has printed a token.
func fakeGH() {
	if failure := os.Getenv("FAKE_GH_FAILURE"); failure != "" {
		fmt.Println("fake-printed-token")
		fmt.Fprintln(os.Stderr, failure)
		os.Exit(1)
	}
	want := []string{"auth", "token", "--hostname", "github.com"}
	args := os.Args[1:]
	if len(args) < len(want) || !slices.Equal(args[:len(want)], want) {
		fmt.Fprintf(os.Stderr, "unexpected arguments: %q\n", args)
		os.Exit(1)
	}
	user, message := "", "no oauth token found for github.com"
	if rest := args[len(want):]; len(rest) > 0 {
		user = strings.TrimPrefix(rest[0], "--user=")
		message += " account " + user
	}
	for account := range strings.FieldsSeq(os.Getenv("FAKE_GH_TOKENS")) {
		login, token, _ := strings.Cut(account, "=")
		if user == "" || user == login {
			fmt.Println(token)
			return
		}
	}
	fmt.Fprintln(os.Stderr, message)
	os.Exit(1)
}

func TestSetUpTerminal(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		terminal *os.File // the only stream that is one
		err      error
		want     cli.Terminal
		turnedOn bool
	}{
		"a terminal":              {os.Stdout, nil, cli.Terminal{StdoutIsTTY: true, StdoutRows: 40}, true},
		"a console without codes": {os.Stdout, errors.New("not supported"), cli.Terminal{StdoutIsTTY: true, StdoutIsPlain: true, StdoutRows: 40}, false},
		"only stderr":             {os.Stderr, nil, cli.Terminal{StderrIsTTY: true}, false},
		"a pipe":                  {os.Stdin, nil, cli.Terminal{StdinIsTTY: true}, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var asked []*os.File
			turnedOn := false
			got, restore := setUpTerminal(
				func(file *os.File) bool { return file == tt.terminal },
				func(*os.File) (int, int) { return 120, 40 },
				func(file *os.File) (func(), error) {
					asked = append(asked, file)
					if tt.err != nil {
						return nil, tt.err
					}
					turnedOn = true
					return func() { turnedOn = false }, nil
				})
			if got != tt.want || turnedOn != tt.turnedOn {
				t.Errorf("got %+v and codes turned on: %v, want %+v and %v", got, turnedOn, tt.want, tt.turnedOn)
			}
			if tt.want.StdoutIsTTY != slices.Equal(asked, []*os.File{os.Stdout}) {
				t.Errorf("codes were turned on for %v, want only stdout, and only when it is a terminal", asked)
			}
			restore()
			if turnedOn {
				t.Error("restore left the codes on")
			}
		})
	}
}

// watchCommand is a watch in a process of its own, with almost no environment.
func watchCommand(t *testing.T, env ...string) *exec.Cmd {
	t.Helper()
	dir := t.TempDir()
	config := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(config, []byte("github: {token: fake-config-token}\nprofiles: {backend: {repo: yourorg/backend}}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "porthole", "todo", "--watch", "1h", "--profile", "backend")
	cmd.Env = append([]string{"PORTHOLE_CONFIG=" + config, "XDG_CACHE_HOME=" + dir}, env...)
	return cmd
}

// The first Ctrl-C asks the program to stop, and it may be unable to.
func TestASecondCtrlCEndsAWatchThatHangs(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("a program cannot send Ctrl-C to another one there")
	}
	cmd := watchCommand(t, "GITHUB_HANGS=1")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if !bufio.NewScanner(stdout).Scan() {
		t.Fatal("the program did not send a request")
	}
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	for range 100 {
		_ = cmd.Process.Signal(os.Interrupt) // it fails when the program has ended
		select {
		case err := <-ended:
			if err == nil {
				t.Error("exit code = 0, want the end by a signal")
			}
			return
		case <-time.After(50 * time.Millisecond):
		}
	}
	_ = cmd.Process.Kill()
	t.Error("the program still runs after 100 times Ctrl-C")
}

// A signal that nothing listens for ends a program with another exit code.
func TestCtrlCEndsAWatch(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("a program cannot send Ctrl-C to another one there")
	}
	for name, signal := range map[string]os.Signal{"Ctrl-C": os.Interrupt, "a stop by the system": syscall.SIGTERM} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// The second refresh would come too late for the test.
			cmd := watchCommand(t, "RECORDINGS="+filepath.Join("internal", "cli", "testdata", "recordings", "todo-empty"))
			var stderr strings.Builder
			cmd.Stderr = &stderr
			stdout, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			lines := bufio.NewScanner(stdout)
			for lines.Scan() {
				if strings.HasPrefix(lines.Text(), "TITLE") {
					break
				}
			}
			if err := cmd.Process.Signal(signal); err != nil {
				t.Fatal(err)
			}
			for lines.Scan() {
				t.Errorf("there is another line: %q", lines.Text())
			}
			if err := cmd.Wait(); err != nil || stderr.String() != "" {
				t.Errorf("the program ended with %v and stderr %q, want exit code 0 and no stderr", err, stderr.String())
			}
		})
	}
}

// TestScripts runs the scripts in testdata/script. Each starts the program as a
// separate process, in its own directory and with almost no environment, so the
// user's own config and tokens stay out.
func TestScripts(t *testing.T) {
	t.Parallel()
	recordings, err := filepath.Abs(filepath.Join("internal", "cli", "testdata", "recordings"))
	if err != nil {
		t.Fatal(err)
	}
	testscript.Run(t, testscript.Params{
		Setup: func(env *testscript.Env) error {
			env.Setenv("ALL_RECORDINGS", recordings)
			return nil
		},
		Dir:                 "testdata/script",
		RequireExplicitExec: true,
		RequireUniqueNames:  true,
		Cmds:                map[string]func(*testscript.TestScript, bool, []string){"exits": exits},
	})
}

// exits is a script command: "exits CODE PROGRAM ARGS..." runs a program and
// checks its exact exit code. "! exec" accepts every code but 0.
func exits(ts *testscript.TestScript, neg bool, args []string) {
	if neg || len(args) < 2 {
		ts.Fatalf("usage: exits CODE PROGRAM ARGS...")
	}
	want, err := strconv.Atoi(args[0])
	ts.Check(err)
	got := 0
	if err := ts.Exec(args[1], args[2:]...); err != nil {
		exit, ok := errors.AsType[*exec.ExitError](err)
		if !ok {
			ts.Fatalf("run %s: %v", args[1], err)
		}
		got = exit.ExitCode()
	}
	if got != want {
		ts.Fatalf("exit code = %d, want %d", got, want)
	}
}
