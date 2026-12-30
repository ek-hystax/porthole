// Porthole shows which pull requests need your attention.
package main

import (
	"context"
	"net/http"
	"os"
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
	facts, restore := setUpTerminal(func(file *os.File) bool { return term.IsTerminal(int(file.Fd())) }, turnOnEscapeCodes)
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
	}
	return app.Run(context.Background(), os.Args)
}

// setUpTerminal finds out what the streams are connected to, and prepares a terminal
// for colours and links. restore undoes that. Tests replace the two functions, because
// their streams are never a terminal.
func setUpTerminal(isTerminal func(*os.File) bool, turnOnCodes func(*os.File) (func(), error)) (facts cli.Terminal, restore func()) {
	facts = cli.Terminal{StdinIsTTY: isTerminal(os.Stdin), StdoutIsTTY: isTerminal(os.Stdout)}
	restore = func() {}
	if !facts.StdoutIsTTY {
		return facts, restore
	}
	undo, err := turnOnCodes(os.Stdout)
	if err != nil {
		facts.StdoutIsPlain = true
		return facts, restore
	}
	return facts, undo
}
