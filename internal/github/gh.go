package github

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// The reasons why gh has no token to give.
var (
	ErrNoGH      = errors.New("gh is not installed")
	ErrNoGHLogin = errors.New("gh is not logged in to github.com")
)

// TokenFromGH asks the gh command for the token of a github.com account. An
// empty user means the account that is active in gh. The error is ErrNoGH,
// ErrNoGHLogin or one that says gh failed.
//
// The error never holds what gh printed. The token goes to stdout, and a
// wrapper around gh could put one on stderr. The one exception is a complaint
// about a flag, which repeats only the arguments given here. Old versions of gh
// make it, because they do not know --user.
func TokenFromGH(ctx context.Context, user string) (string, error) {
	// Without --hostname, GH_HOST could pick another server.
	args := []string{"auth", "token", "--hostname", "github.com"}
	if user != "" {
		args = append(args, "--user="+user)
	}
	out, err := exec.CommandContext(ctx, "gh", args...).Output()
	// Go does not run a program from the current directory, and says ErrDot.
	if errors.Is(err, exec.ErrNotFound) || errors.Is(err, exec.ErrDot) {
		return "", ErrNoGH
	}
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		// "no oauth token found for github.com", in older versions "no oauth token".
		text := strings.TrimSpace(string(exit.Stderr))
		if strings.HasPrefix(text, "no oauth token") {
			return "", ErrNoGHLogin
		}
		// The exit code is written out, so that the error does not carry stderr along.
		if firstLine, _, _ := strings.Cut(text, "\n"); strings.HasPrefix(firstLine, "unknown flag: --") {
			return "", fmt.Errorf(`"gh auth token" failed: %s (exit status %d)`, strings.TrimSpace(firstLine), exit.ExitCode())
		}
		return "", fmt.Errorf(`"gh auth token" failed with exit status %d. "gh auth status" may say why`, exit.ExitCode())
	}
	if err != nil {
		return "", fmt.Errorf(`"gh auth token" failed: %w`, err)
	}
	token := strings.TrimSpace(string(out))
	if token == "" {
		return "", ErrNoGHLogin
	}
	return token, nil
}
