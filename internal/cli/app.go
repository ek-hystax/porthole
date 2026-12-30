// Package cli holds the commands and joins the other packages together.
package cli

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/ek-hystax/porthole/internal/table"
)

// App is everything a command may use from outside the program. main fills it
// with the real things and tests fill it with fakes. A command that needs one
// of these takes the App as an argument. No command reads the network, the
// clock, the environment or the standard streams from globals.
type App struct {
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer

	// Dir is the current directory, or "" when it is not known.
	Dir string
	// Terminal says what the streams are connected to.
	Terminal Terminal
	// HTTP sends every request to GitHub and Jira.
	HTTP http.RoundTripper
	// Now returns the current time.
	Now func() time.Time
	// Getenv returns an environment variable, or "" when it is not set.
	Getenv func(string) string
	// GHToken asks the gh command for the token of a GitHub account. An empty
	// user means the account that is active in gh. The error is github.ErrNoGH or
	// github.ErrNoGHLogin when gh has no token to give.
	GHToken func(ctx context.Context, user string) (string, error)
}

// Terminal holds terminal facts as plain values, so a test can set them without
// a real terminal. The zero value means the streams are pipes or files.
type Terminal struct {
	StdinIsTTY  bool
	StdoutIsTTY bool
	// StdoutIsPlain says that the terminal shows escape codes in place of doing what
	// they say, as an old Windows console does.
	StdoutIsPlain bool
}

// tableFormat says whether a table may have colours and links. NO_COLOR is about
// colours only (no-color.org). A terminal that does not know links ignores them, but
// one that calls itself dumb knows no codes at all.
func (a *App) tableFormat() table.Format {
	codes := a.Terminal.StdoutIsTTY && !a.Terminal.StdoutIsPlain && a.Getenv("TERM") != "dumb"
	return table.Format{Colours: codes && a.Getenv("NO_COLOR") == "", Links: codes}
}

// Run runs the command line in args and returns the exit code. args[0] is the
// name the program was started as, like os.Args[0].
func (a *App) Run(ctx context.Context, args []string) int {
	root := newRootCmd(a, programName(args[0]))
	root.SetArgs(args[1:])
	root.SetIn(a.Stdin)
	root.SetOut(a.Stdout)
	root.SetErr(a.Stderr)
	if err := root.ExecuteContext(ctx); err != nil {
		fmt.Fprintf(a.Stderr, "%s: %v\n", root.Name(), err)
		return 1
	}
	return 0
}

// programName turns the path the program was started as into the name to print:
// "prt" for both /usr/local/bin/prt and prt.exe.
func programName(startedAs string) string {
	name := filepath.Base(startedAs)
	if ext := filepath.Ext(name); strings.EqualFold(ext, ".exe") {
		return strings.TrimSuffix(name, ext)
	}
	return name
}
