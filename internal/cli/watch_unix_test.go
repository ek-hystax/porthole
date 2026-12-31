//go:build unix

package cli_test

import (
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ek-hystax/porthole/internal/cli"
)

// This warning comes before the first table, which would wipe it. It goes when the user
// has fixed the file.
func TestWatchKeepsTheWarningAboutTheConfigFile(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		m := watchMachine(t, watchConfig, "First", "Second", "Third")
		path := m.env["PORTHOLE_CONFIG"]
		if err := os.Chmod(path, 0o644); err != nil {
			t.Fatal(err)
		}
		w := startWatching(t, m, "todo", "-w", "-p", "backend")
		for _, output := range []string{w.output.String(), w.after(5 * time.Minute)} {
			if got := screen(t, output); strings.Count(got, "\nprt: warning: other users on this machine can read "+path) != 1 {
				t.Errorf("the screen shows %q, want the warning once", got)
			}
		}
		if err := os.Chmod(path, 0o600); err != nil {
			t.Fatal(err)
		}
		if got := screen(t, w.after(5*time.Minute)); strings.Contains(got, "warning") {
			t.Errorf("the screen shows %q, want no warning", got)
		}
		w.stop(t)
	})
}

// Nothing wipes the warning here, so it is not repeated.
func TestWatchPrintsTheWarningAboutTheConfigFileOnceToAPipe(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		m := watchMachine(t, watchConfig, "First", "Second")
		m.terminal = cli.Terminal{}
		if err := os.Chmod(m.env["PORTHOLE_CONFIG"], 0o644); err != nil {
			t.Fatal(err)
		}
		w := startWatching(t, m, "todo", "-w", "-p", "backend")
		if got := w.after(5 * time.Minute); strings.Count(got, "warning") != 1 {
			t.Errorf("output = %q, want one warning", got)
		}
		w.stop(t)
	})
}
