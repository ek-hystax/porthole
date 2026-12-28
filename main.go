// Porthole shows which pull requests need your attention.
package main

import (
	"context"
	"net/http"
	"os"
	"time"

	"github.com/ek-hystax/porthole/internal/cli"
)

func main() {
	// Terminal and GHToken stay unset until a command needs them.
	app := cli.App{
		Stdin:  os.Stdin,
		Stdout: os.Stdout,
		Stderr: os.Stderr,
		HTTP:   http.DefaultTransport,
		Now:    time.Now,
		Getenv: os.Getenv,
	}
	os.Exit(app.Run(context.Background(), os.Args))
}
