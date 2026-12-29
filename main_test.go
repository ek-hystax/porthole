package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/rogpeppe/go-internal/testscript"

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

// offlineMain is main without the network. Every request fails.
func offlineMain() {
	os.Exit(run(&replay.Transport{}))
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

// TestScripts runs the scripts in testdata/script. Each starts the program as a
// separate process, in its own directory and with almost no environment, so the
// user's own config and tokens stay out.
func TestScripts(t *testing.T) {
	t.Parallel()
	testscript.Run(t, testscript.Params{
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
