package cli

import (
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// No command has the rule for arguments yet, so this test calls the function itself.
func TestJoinWatchInterval(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		args string
		// want is for a command without arguments, and wantWithArguments for one that
		// takes PRs. There an interval needs a unit.
		want, wantWithArguments string
	}{
		{"", "", ""},
		{"--watch", "--watch", "--watch"},
		{"--watch 10m", "--watch=10m", "--watch=10m"},
		{"-w 10m", "--watch=10m", "--watch=10m"},
		{"--watch=10m 1154", "--watch=10m 1154", "--watch=10m 1154"},
		{"-w=10m 1154", "-w=10m 1154", "-w=10m 1154"},
		{"--watch 10m 886", "--watch=10m 886", "--watch=10m 886"},
		{"--watch 1h30m 886", "--watch=1h30m 886", "--watch=1h30m 886"},
		{"--watch 1154", "--watch=1154", "--watch 1154"},
		{"--watch 0", "--watch=0", "--watch 0"},
		{"--watch 1ms", "--watch=1ms", "--watch=1ms"},
		{"--watch PROJ-12", "--watch=PROJ-12", "--watch PROJ-12"},
		{"--watch main", "--watch=main", "--watch main"},
		{"1154 --watch 10m", "1154 --watch=10m", "1154 --watch=10m"},
		{"--watch --long 10m", "--watch --long 10m", "--watch --long 10m"},
		{"-lw 10m", "-l --watch=10m", "-l --watch=10m"},
		{"-lw 1154", "-l --watch=1154", "-lw 1154"},
		{"-l 10m", "-l 10m", "-l 10m"},
		{"--watch -5m", "--watch=-5m", "--watch=-5m"},
		{"--watch -1", "--watch=-1", "--watch -1"},
		{"--watch -", "--watch -", "--watch -"},
		{"-p -w 10m", "-p -w 10m", "-p -w 10m"}, // the profile -w
		{"-lp -w 10m", "-lp -w 10m", "-lp -w 10m"},
		{"--profile --watch 10m", "--profile --watch 10m", "--profile --watch 10m"},
		{"--profile=x --watch 10m", "--profile=x --watch=10m", "--profile=x --watch=10m"},
		{"--profile -- --watch 10m", "--profile -- --watch=10m", "--profile -- --watch=10m"}, // the profile --
		{"-pw 10m", "-pw 10m", "-pw 10m"},                                                    // the profile w
		{"-xw 10m", "-xw 10m", "-xw 10m"},                                                    // no such flag
		{"-éw 10m", "-éw 10m", "-éw 10m"},                                                    // nor can there be one
		{"-- --watch 10m", "-- --watch 10m", "-- --watch 10m"},
		{"--watch -- 10m", "--watch -- 10m", "--watch -- 10m"},
		{"-w 10m -- -w 20m", "--watch=10m -- -w 20m", "--watch=10m -- -w 20m"},
	} {
		t.Run(tt.args, func(t *testing.T) {
			t.Parallel()
			for needsUnit, want := range map[bool]string{false: tt.want, true: tt.wantWithArguments} {
				cmd := &cobra.Command{}
				cmd.Flags().BoolP("long", "l", false, "")
				cmd.Flags().StringP("profile", "p", "", "")
				addWatchFlag(cmd, &watchFlag{needsUnit: needsUnit})
				if got := joinWatchInterval(cmd, strings.Fields(tt.args)); !slices.Equal(got, strings.Fields(want)) {
					t.Errorf("needsUnit = %v: got %q, want %q", needsUnit, got, want)
				}
			}
		})
	}
}

func TestJoinWatchIntervalLeavesTheNameOfTheCommand(t *testing.T) {
	t.Parallel()
	for args, want := range map[string]string{
		"-lw todo":              "-lw todo",
		"--watch todo --watch":  "--watch todo --watch",
		"--watch 10m todo":      "--watch=10m todo",
		"todo --watch todo":     "todo --watch=todo",
		"-p todo --watch todo":  "-p todo --watch todo", // the profile todo
		"--profile -w todo -l":  "--profile -w todo -l",
		"-p x todo --watch 10m": "-p x todo --watch=10m",
	} {
		t.Run(args, func(t *testing.T) {
			t.Parallel()
			root, cmd := &cobra.Command{Use: "prt"}, &cobra.Command{Use: "todo"}
			root.PersistentFlags().StringP("profile", "p", "", "")
			cmd.Flags().BoolP("long", "l", false, "")
			addWatchFlag(cmd, &watchFlag{})
			root.AddCommand(cmd)
			if got := joinWatchInterval(cmd, strings.Fields(args)); !slices.Equal(got, strings.Fields(want)) {
				t.Errorf("got %q, want %q", got, want)
			}
		})
	}
}

func TestACommandWithoutAWatchKeepsItsArguments(t *testing.T) {
	t.Parallel()
	args := []string{"--watch", "10m"}
	if got := joinWatchInterval(&cobra.Command{}, args); !slices.Equal(got, args) {
		t.Errorf("got %q, want %q", got, args)
	}
}

// fakeScreen is a small terminal that does not know the codes to wait for a whole redraw. As
// in xterm, the cursor stays on the last character of a full line until the next one.
type fakeScreen struct {
	cells    [][]byte
	row, col int
	leastSet int // the fewest lines with text since it was last reset
}

func newFakeScreen(rows, columns int) *fakeScreen {
	s := &fakeScreen{cells: make([][]byte, rows)}
	for i := range s.cells {
		s.cells[i] = []byte(strings.Repeat(" ", columns))
	}
	return s
}

func (s *fakeScreen) lines() []string {
	var lines []string
	for _, cells := range s.cells {
		lines = append(lines, strings.TrimRight(string(cells), " "))
	}
	return lines
}

func (s *fakeScreen) newLine() {
	s.col = 0
	if s.row++; s.row == len(s.cells) {
		s.row--
		s.cells = append(s.cells[1:], []byte(strings.Repeat(" ", len(s.cells[0]))))
	}
}

func (s *fakeScreen) clear(row, from int) {
	for i := from; i < len(s.cells[row]); i++ {
		s.cells[row][i] = ' '
	}
}

func (s *fakeScreen) Write(p []byte) (int, error) {
	columns := len(s.cells[0])
	for text := string(p); text != ""; {
		switch {
		case strings.HasPrefix(text, "\x1b["):
			end := strings.IndexFunc(text[2:], func(r rune) bool { return r >= '@' && r <= '~' }) + 3
			switch code := text[2:end]; code {
			case "H":
				s.row, s.col = 0, 0
			case "K", "J":
				s.clear(s.row, min(s.col, columns-1))
				for row := s.row + 1; code == "J" && row < len(s.cells); row++ {
					s.clear(row, 0)
				}
			}
			text = text[end:]
		case text[0] == '\n':
			s.newLine()
			text = text[1:]
		default:
			if s.col == columns {
				s.newLine()
			}
			s.cells[s.row][s.col] = text[0]
			s.col++
			text = text[1:]
		}
		filled := 0
		for _, line := range s.lines() {
			if line != "" {
				filled++
			}
		}
		s.leastSet = min(s.leastSet, filled)
	}
	return len(p), nil
}

// A terminal can show any state between the codes. The old table then has to be there until
// the new one is over it.
func TestRedraw(t *testing.T) {
	t.Parallel()
	const columns = 10
	old := frame{table: "old header\nold 1 wraps to a line\nold 2 xx\nold 3 xx\n", notes: "an old note\n"}
	for name, tt := range map[string]struct {
		next     frame
		want     []string
		leastSet int
	}{
		"shorter lines": {frame{table: "new\nn1\nn2\nn3\nn4\nn5\n"}, []string{"new", "n1", "n2", "n3", "n4", "n5"}, 6},
		"full lines": {
			frame{table: "\x1b[2m0123456789\x1b[0m\n01234567890123456789\nab\n"},
			[]string{"0123456789", "0123456789", "0123456789", "ab"},
			4,
		},
		"a line that wraps":  {frame{table: "new\n0123456789a\nb\n"}, []string{"new", "0123456789", "a", "b"}, 4},
		"with a note":        {frame{table: "new\nn1\n", notes: "note\n"}, []string{"new", "n1", "", "note"}, 2},
		"an empty old place": {frame{table: "\n\n\n\n\n"}, nil, 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			const rows = 12
			screen := newFakeScreen(rows, columns)
			out := watchOutput{app: &App{Stdout: screen, Stderr: screen, StdoutColumns: func() int { return columns }}, redraws: true}
			if err := out.show(old); err != nil {
				t.Fatal(err)
			}
			screen.leastSet = rows
			if err := out.show(tt.next); err != nil {
				t.Fatal(err)
			}
			want := append(slices.Clone(tt.want), make([]string, rows-len(tt.want))...)
			if got := screen.lines(); !slices.Equal(got, want) {
				t.Errorf("the screen shows %q, want %q", got, want)
			}
			if screen.leastSet < tt.leastSet {
				t.Errorf("only %d lines had text for a moment, want at least %d", screen.leastSet, tt.leastSet)
			}
		})
	}
}

// The user can change the width of the window between two redraws.
func TestARedrawAfterAResize(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		before, now int
		old, next   string
		want        []string
	}{
		"narrower, as wide as the line":   {15, 10, "old\n", "0123456789\n", []string{"0123456789", "", ""}},
		"wider, as wide as the line":      {8, 10, "old\n", "0123456789\n", []string{"0123456789", "", ""}},
		"wider than a line that was full": {5, 10, "a long one\n", "short\n", []string{"short", "", ""}},
		"narrower than a line that was full": {
			15, 10, "0123456789\n0123456789\n", "0123456789abcde\n", []string{"0123456789", "abcde", ""},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			screen, columns := newFakeScreen(3, 10), tt.before
			out := watchOutput{app: &App{Stdout: screen, Stderr: screen, StdoutColumns: func() int { return columns }}, redraws: true}
			if err := out.show(frame{table: tt.old}); err != nil {
				t.Fatal(err)
			}
			columns = tt.now
			if err := out.show(frame{table: tt.next}); err != nil {
				t.Fatal(err)
			}
			if got := screen.lines(); !slices.Equal(got, tt.want) {
				t.Errorf("the screen shows %q, want %q", got, tt.want)
			}
		})
	}
}

// Stderr can be a file.
func TestARedrawSendsNoCodesToStderr(t *testing.T) {
	t.Parallel()
	var stderr strings.Builder
	out := watchOutput{app: &App{Stdout: io.Discard, Stderr: &stderr, StdoutColumns: func() int { return 0 }}, redraws: true}
	if err := out.show(frame{table: "table\n", notes: "note\n"}); err != nil {
		t.Fatal(err)
	}
	if got, want := stderr.String(), "\nnote\n"; got != want {
		t.Errorf("stderr = %q, want %q", got, want)
	}
}
