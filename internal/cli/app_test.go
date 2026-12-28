package cli_test

import (
	"bytes"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/ek-hystax/porthole/internal/cli"
)

type result struct {
	code           int
	stdout, stderr string
}

// run starts the tool in-process. args[0] is the name the binary was started
// as, like os.Args[0].
func run(t *testing.T, args ...string) result {
	t.Helper()
	var stdout, stderr bytes.Buffer
	app := cli.App{Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr}
	code := app.Run(t.Context(), args)
	return result{code, stdout.String(), stderr.String()}
}

func TestVersionPrintsAVersion(t *testing.T) {
	t.Parallel()
	got := run(t, "porthole", "--version")
	if got.code != 0 || got.stderr != "" {
		t.Errorf("exit code = %d, stderr = %q, want 0 and no stderr", got.code, got.stderr)
	}
	if want := regexp.MustCompile(`^porthole version \S+\n$`); !want.MatchString(got.stdout) {
		t.Errorf("stdout = %q, want a match for %s", got.stdout, want)
	}
}

func TestHelpShowsTheNameTheBinaryWasStartedAs(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		startedAs string
		want      string
	}{
		"full name":       {"porthole", "Usage:\n  porthole [flags]\n"},
		"alias":           {"prt", "Usage:\n  prt [flags]\n"},
		"alias by path":   {filepath.Join("some", "bin", "prt"), "Usage:\n  prt [flags]\n"},
		"Windows alias":   {"prt.exe", "Usage:\n  prt [flags]\n"},
		"upper-case .EXE": {"PRT.EXE", "Usage:\n  PRT [flags]\n"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := run(t, tt.startedAs, "--help")
			if got.code != 0 || got.stderr != "" {
				t.Errorf("exit code = %d, stderr = %q, want 0 and no stderr", got.code, got.stderr)
			}
			if !strings.Contains(got.stdout, tt.want) {
				t.Errorf("stdout = %q, want it to contain %q", got.stdout, tt.want)
			}
		})
	}
}

func TestErrorsShowTheNameTheBinaryWasStartedAs(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		args []string
		want string
	}{
		"unknown flag":    {[]string{"prt", "--nope"}, "prt: unknown flag: --nope\n"},
		"unknown command": {[]string{"prt", "nope"}, "prt: unknown command \"nope\" for \"prt\"\n"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := run(t, tt.args...)
			if got.code != 1 || got.stdout != "" {
				t.Errorf("exit code = %d, stdout = %q, want 1 and no stdout", got.code, got.stdout)
			}
			if got.stderr != tt.want {
				t.Errorf("stderr = %q, want %q", got.stderr, tt.want)
			}
		})
	}
}
