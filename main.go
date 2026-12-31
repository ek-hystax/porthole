// Porthole shows which pull requests need your attention.
package main

import (
	"context"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"golang.org/x/term"

	"github.com/ek-hystax/porthole/internal/cli"
	"github.com/ek-hystax/porthole/internal/github"
)

func main() {
	os.Exit(run(http.DefaultTransport))
}

// run is the whole program apart from the network, which the end-to-end scripts
// replace.
func run(transport http.RoundTripper) int {
	// Getwd fails when the current directory was deleted. It then returns "", and
	// commands that do not need a directory still work.
	dir, _ := os.Getwd()
	facts, restore := setUpTerminal(func(file *os.File) bool { return term.IsTerminal(int(file.Fd())) }, terminalSize, turnOnEscapeCodes)
	defer restore()
	app := cli.App{
		Stdin:    os.Stdin,
		Stdout:   os.Stdout,
		Stderr:   os.Stderr,
		Dir:      dir,
		Terminal: facts,
		HTTP:     transport,
		Now:      time.Now,
		Getenv:   os.Getenv,
		GHToken:  github.TokenFromGH,

		StopOnSignal: stopOnSignal,
		StdoutColumns: func() int {
			columns, _ := terminalSize(os.Stdout)
			return columns
		},
	}
	return app.Run(context.Background(), os.Args)
}

// stopOnSignal returns a context that is done after Ctrl-C or a stop by the system. The next
// one ends the program at once, in case it cannot stop by itself.
func stopOnSignal(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	context.AfterFunc(ctx, stop)
	return ctx, stop
}

// terminalSize returns how many columns and lines a terminal shows, or 0 when it does not
// say.
func terminalSize(file *os.File) (columns, rows int) {
	columns, rows, err := term.GetSize(int(file.Fd()))
	if err != nil {
		return 0, 0
	}
	return columns, rows
}

// setUpTerminal finds out what the streams are connected to, and prepares a terminal
// for colours and links. restore undoes that. Tests replace the functions, because
// their streams are never a terminal.
func setUpTerminal(isTerminal func(*os.File) bool, size func(*os.File) (columns, rows int), turnOnCodes func(*os.File) (func(), error)) (facts cli.Terminal, restore func()) {
	facts = cli.Terminal{StdinIsTTY: isTerminal(os.Stdin), StdoutIsTTY: isTerminal(os.Stdout), StderrIsTTY: isTerminal(os.Stderr)}
	restore = func() {}
	if !facts.StdoutIsTTY {
		return facts, restore
	}
	_, facts.StdoutRows = size(os.Stdout)
	undo, err := turnOnCodes(os.Stdout)
	if err != nil {
		facts.StdoutIsPlain = true
		return facts, restore
	}
	return facts, undo
}
