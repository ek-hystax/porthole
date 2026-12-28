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
	// Getwd fails when the current directory was deleted. It then returns "", and
	// commands that do not need a directory still work.
	dir, _ := os.Getwd()
	// Terminal and GHToken stay unset until a command needs them.
	app := cli.App{
		Stdin:  os.Stdin,
		Stdout: os.Stdout,
		Stderr: os.Stderr,
		Dir:    dir,
		HTTP:   http.DefaultTransport,
		Now:    time.Now,
		Getenv: os.Getenv,
	}
	os.Exit(app.Run(context.Background(), os.Args))
}
