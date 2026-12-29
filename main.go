// Porthole shows which pull requests need your attention.
package main

import (
	"context"
	"net/http"
	"os"
	"time"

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
	// Terminal stays unset until a command needs it.
	app := cli.App{
		Stdin:   os.Stdin,
		Stdout:  os.Stdout,
		Stderr:  os.Stderr,
		Dir:     dir,
		HTTP:    transport,
		Now:     time.Now,
		Getenv:  os.Getenv,
		GHToken: github.TokenFromGH,
	}
	return app.Run(context.Background(), os.Args)
}
