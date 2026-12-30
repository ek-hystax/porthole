//go:build record

package cli_test

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ek-hystax/porthole/internal/replay"
)

// TestRecord runs commands against GitHub and saves the scrubbed answers in
// testdata/recordings. It only reads from GitHub, as the account that is active
// in gh:
//
//	go test -tags record -run '^TestRecord$' -count=1 ./internal/cli
//
// Look at the changed files before you commit them.
func TestRecord(t *testing.T) {
	const config = "github: {token: fake-config-token}\nprofiles: {backend: {repo: yourorg/backend}}\n"
	recorder := replay.NewRecorder(ghAPI{}, nil)
	m := newMachine(t, config)
	m.http = recorder
	if got := m.run(t, "profile", "show", "backend"); got.code != 0 {
		t.Fatalf("the command failed: %s", got.stderr)
	}
	if err := recorder.Save(filepath.Join("testdata", "recordings", "profile-show")); err != nil {
		t.Fatal(err)
	}
}

// TestRecordTodo records "todo --json" and "todo --long" for a real repo, given as
// owner/name:
//
//	PORTHOLE_RECORD_REPO=owner/name go test -tags record -run TestRecordTodo -count=1 ./internal/cli
//
// It shows whether GitHub still accepts the queries. The recordings that the tests
// use are written by hand, because no real repo has every case. This one has the
// real numbers and times of PRs, so it is not meant to be committed when the
// repo is private.
func TestRecordTodo(t *testing.T) {
	repo := os.Getenv("PORTHOLE_RECORD_REPO")
	owner, name, ok := strings.Cut(repo, "/")
	if !ok {
		t.Skip("PORTHOLE_RECORD_REPO is not set to owner/name")
	}
	for directory, output := range map[string]string{"json": "--json", "long": "--long"} {
		t.Run(directory, func(t *testing.T) {
			recorder := replay.NewRecorder(ghAPI{}, map[string]string{repo: "yourorg/backend", owner: "yourorg", name: "backend"},
				"involves", "team-review-requested", "me", "is", "open", "draft", "-is", "-author", "sort", "created-asc", "repo", "type", "pr")
			m := newMachine(t, "github: {token: fake-config-token}\nprofiles: {backend: {repo: "+repo+"}}\n")
			m.http = recorder
			if got := m.run(t, "todo", output, "--include-drafts", "--profile", "backend"); got.code != 0 {
				t.Fatalf("the command failed: %s", got.stderr)
			}
			if err := recorder.Save(filepath.Join("testdata", "recordings", "todo-real", directory)); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// ghAPI sends requests with "gh api", which adds its own token. The real token
// therefore never enters this process.
type ghAPI struct{}

func (ghAPI) RoundTrip(req *http.Request) (*http.Response, error) {
	defer req.Body.Close()
	// Without a body, --input would still turn a GET into a request that has one.
	args := []string{"api", "--include", "--method", req.Method, "--hostname", "github.com", strings.TrimPrefix(req.URL.RequestURI(), "/")}
	body, err := io.ReadAll(req.Body)
	if err != nil {
		return nil, err
	}
	if len(body) > 0 {
		args = append(args, "--input", "-")
	}
	cmd := exec.CommandContext(req.Context(), "gh", args...)
	cmd.Stdin = bytes.NewReader(body)
	// gh fails on a status of 400 or more and on GraphQL errors, and prints the
	// answer anyway.
	out, err := cmd.Output()
	if exit, ok := errors.AsType[*exec.ExitError](err); err != nil && (!ok || len(out) == 0) {
		if ok {
			return nil, fmt.Errorf("gh api: %w: %s", err, exit.Stderr)
		}
		return nil, fmt.Errorf("gh api: %w", err)
	}
	return http.ReadResponse(bufio.NewReader(bytes.NewReader(out)), req)
}
