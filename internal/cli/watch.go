package cli

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/ek-hystax/porthole/internal/config"
	"github.com/ek-hystax/porthole/internal/github"
	"github.com/ek-hystax/porthole/internal/table"
)

const watchFlagName = "watch"

// watchFlag is the value of --watch.
type watchFlag struct {
	on       bool
	interval *time.Duration // nil when the flag was given without one
	// needsUnit is for a command that takes arguments, where "--watch 1154" asks for PR
	// 1154. An interval that is an argument of its own then has to be like 10m.
	needsUnit bool
}

// noInterval is what --watch without an interval sets. The help prints it, as
// "--watch[=INTERVAL]".
const noInterval = "INTERVAL"

// Set is a part of pflag.Value.
func (w *watchFlag) Set(text string) error {
	w.on = true
	if text == noInterval {
		return nil
	}
	if onlyDigits(text) {
		text += "s"
	}
	interval, err := time.ParseDuration(text)
	if err != nil || interval < config.MinWatchInterval {
		return fmt.Errorf("use an interval of %s or longer, such as 30s, 5m or 1h30m, or a number of seconds, as in --watch=90", config.MinWatchInterval)
	}
	w.interval = &interval
	return nil
}

func (w *watchFlag) String() string {
	if w.interval == nil {
		return ""
	}
	return shortDuration(*w.interval)
}

// Type is a part of pflag.Value. The help shows no name for the value of a "bool", so
// noInterval is the only one there.
func (*watchFlag) Type() string { return "bool" }

// addWatchFlag gives a command the flag --watch.
func addWatchFlag(cmd *cobra.Command, value *watchFlag) {
	cmd.Flags().VarP(value, watchFlagName, "w", "refresh the table until Ctrl-C, every 5m or as the preferences say, or every INTERVAL, such as 30s, 10m or 1h30m")
	cmd.Flags().Lookup(watchFlagName).NoOptDefVal = noInterval
}

// joinWatchInterval turns "--watch 10m" and "-w 10m" into "--watch=10m". Cobra takes an
// interval that is an argument of its own for an argument of the command, because a flag
// can only have an optional value after a "=". args are those of the whole command line.
func joinWatchInterval(cmd *cobra.Command, args []string) []string {
	flag := cmd.Flags().Lookup(watchFlagName)
	if flag == nil {
		return args
	}
	value := flag.Value.(*watchFlag)
	cmd.InheritedFlags() // adds the flags of the root command to cmd.Flags()
	named := !cmd.HasParent()
	var joined []string
	for len(args) > 0 && args[0] != "--" {
		arg, rest := args[0], args[1:]
		others, last := openFlag(cmd, arg)
		switch {
		case last == nil:
			named = named || arg == cmd.Name()
		case len(rest) == 0:
		case last.NoOptDefVal == "":
			// The next argument is the value of this flag, whatever it looks like.
			joined, arg, rest = append(joined, arg), rest[0], rest[1:]
		case last == flag && (named || rest[0] != cmd.Name()) && value.takes(rest[0]):
			if others != "" {
				joined = append(joined, others)
			}
			arg, rest = "--"+watchFlagName+"="+rest[0], rest[1:]
		}
		joined, args = append(joined, arg), rest
	}
	return append(joined, args...)
}

// openFlag returns the flag at the end of an argument that has no value in it, or nil. The
// value can be the next argument. others are the short flags before it, such as "-l" in
// "-lw".
func openFlag(cmd *cobra.Command, arg string) (others string, last *pflag.Flag) {
	if name, long := strings.CutPrefix(arg, "--"); long {
		return "", cmd.Flags().Lookup(name)
	}
	names, short := strings.CutPrefix(arg, "-")
	if !short {
		return "", nil
	}
	for i, name := range names {
		if name > unicode.MaxASCII { // the lookup panics on these
			return "", nil
		}
		flag := cmd.Flags().ShorthandLookup(string(name))
		switch {
		case flag == nil:
			return "", nil
		case i == len(names)-1:
			if i > 0 {
				others = arg[:i+1]
			}
			return others, flag
		case flag.NoOptDefVal == "": // the rest is its value
			return "", nil
		}
	}
	return "", nil
}

// takes says whether the argument after --watch is the interval. Without needsUnit, any
// word is, so that the user sees what is wrong with it. So is a negative number, because no
// flag is a digit.
func (w *watchFlag) takes(arg string) bool {
	if !w.needsUnit {
		after, dash := strings.CutPrefix(arg, "-")
		return !dash || after != "" && onlyDigits(after[:1])
	}
	_, err := time.ParseDuration(arg)
	return err == nil && !onlyDigits(arg)
}

func onlyDigits(text string) bool { return strings.Trim(text, "0123456789") == "" }

// interruptDelay is how much later than another program this one can learn of a Ctrl-C.
const interruptDelay = 100 * time.Millisecond

// restartNote goes below everything that the config file may have caused.
const restartNote = "A change of the config file counts when the watch is started again.\n"

// watch runs show again and again until Ctrl-C, and draws each table over the last one.
// show is the load step and the render step of a command. It gets an app whose output is
// caught, because the old table stays on the screen while the new one loads. When GitHub asks
// for a longer wait than the interval, the next refresh is after that.
func (a *App) watch(cmd *cobra.Command, interval time.Duration, show func(context.Context, *App) error) error {
	ctx, stop := a.StopOnSignal(cmd.Context())
	defer stop()
	every := shortDuration(interval)
	out := watchOutput{app: a, redraws: a.escapeCodes()}
	for {
		var table, notes bytes.Buffer
		caught := *a
		caught.Stdout, caught.Stderr = &table, &notes
		var client *github.Client
		caught.connected = func(c *github.Client) { client = c }
		err := show(ctx, &caught)
		wait := interval
		if client != nil {
			wait = max(wait, client.Wait())
		}
		at, next := a.Now(), time.After(wait)
		if err != nil {
			// The terminal sends Ctrl-C to gh too, and then the token is missing.
			select {
			case <-ctx.Done():
			case <-time.After(interruptDelay):
			}
		}
		switch {
		case ctx.Err() != nil:
			out.endLine()
			return nil
		case err == nil:
			warned := notes.Len() > 0
			if out.redraws {
				a.warnAboutConfigFileAgain(cmd, &notes)
			}
			if wait > interval {
				fmt.Fprintf(&notes, "GitHub asks to wait, so the next refresh is in %s.\n", shortDuration(wait))
			}
			if warned {
				notes.WriteString(restartNote)
			}
			header := fmt.Sprintf("Every %s: %s (Ctrl-C to stop)\nLast updated: %s\n\n", every, commandLine(cmd), at.Format(time.DateTime))
			err = out.show(frame{table: header + table.String(), notes: notes.String()})
		case out.last == nil:
			// There is no table to keep, and the command line itself can be wrong.
			fmt.Fprint(a.Stderr, notes.String())
			return err
		default:
			printError(&notes, cmd, err)
			fmt.Fprintf(&notes, "The refresh at %s failed. The table is from the last one that worked. The next try is in %s.\n%s", at.Format(time.TimeOnly), shortDuration(wait), restartNote)
			err = out.showFailure(notes.String())
		}
		if err != nil {
			return fmt.Errorf("print the table: %w", err)
		}
		select {
		case <-ctx.Done():
			out.endLine()
			return nil
		case <-next:
		}
	}
}

// warnAboutConfigFileAgain repeats a warning of loadConfig, which the first redraw clears.
// It looks at the file again, so the warning goes when the user has fixed that.
func (a *App) warnAboutConfigFileAgain(cmd *cobra.Command, notes io.Writer) {
	if path, err := a.configPath(); err == nil {
		caught := *a
		caught.Stderr = notes
		caught.warnAboutConfigFile(cmd, path)
	}
}

// frame is the output of a refresh that worked.
type frame struct {
	table string // with the lines above it
	notes string // the warnings, which go below the table
}

// watchOutput prints the frames of a watch.
type watchOutput struct {
	app *App
	// redraws says that each frame takes the place of the last one. Without escape codes
	// it goes below that.
	redraws bool
	last    *frame // nil before the first one
}

// show prints a new frame.
func (o *watchOutput) show(next frame) error {
	first := o.last == nil
	o.last = &next
	if o.redraws {
		if first {
			// The redraw clears what the terminal shows. This moves it up, where the user can
			// scroll to it.
			fmt.Fprint(o.app.Stdout, strings.Repeat("\n", o.app.Terminal.StdoutRows))
		}
		return o.redraw("")
	}
	if !first {
		next.table = "\n" + next.table
	}
	_, err := io.WriteString(o.app.Stdout, next.table)
	o.printNotes(next.notes)
	return err
}

// showFailure prints why there is no new frame, below the last one.
func (o *watchOutput) showFailure(failure string) error {
	if o.redraws {
		return o.redraw(failure)
	}
	o.printNotes(failure)
	return nil
}

// These codes put a frame in the place of the last one. The terminal waits for endRedraw
// before it shows anything, so nothing flickers. One that cannot wait ignores that part. For
// it, the new table goes over the old one, and the screen is never cleared as a whole. The
// table is not on the "alternate screen" that editors use, because that one cannot scroll,
// and the top of a long table would be out of reach. The price is that the lines of a long
// table that have left the screen stay in the scrollback after each redraw.
const (
	startRedraw = "\x1b[?2026h\x1b[H"
	clearLine   = "\x1b[K" // from the cursor on
	clearBelow  = "\x1b[J" // from the cursor on
	endRedraw   = "\x1b[?2026l"
)

func (o *watchOutput) redraw(failure string) error {
	if _, err := io.WriteString(o.app.Stdout, startRedraw+paintOver(o.last.table, o.app.StdoutColumns())+clearBelow); err != nil {
		return err
	}
	switch {
	case failure == "":
		o.printNotes(o.last.notes)
	case o.app.Terminal.StderrIsTTY:
		// The failure ends with the same note.
		o.printNotes(strings.TrimSuffix(o.last.notes, restartNote))
	default: // the redraw did not clear the old notes, which are in a file
	}
	o.printNotes(failure)
	_, err := io.WriteString(o.app.Stdout, endRedraw)
	return err
}

// paintOver makes each line of a text clear what is left of an older one in its place.
// columns is the width of the terminal, or 0 when it is not known.
func paintOver(text string, columns int) string {
	var b strings.Builder
	for line := range strings.Lines(text) {
		line, ended := strings.CutSuffix(line, "\n")
		b.WriteString(line)
		// The cursor stays on the last character of a full line, and would clear it. Such a
		// line leaves nothing of the old one.
		if width := table.PrintedWidth(line); columns == 0 || width == 0 || width%columns != 0 {
			b.WriteString(clearLine)
		}
		if ended {
			b.WriteByte('\n')
		}
	}
	return b.String()
}

func (o *watchOutput) printNotes(notes string) {
	if notes != "" {
		fmt.Fprint(o.app.Stderr, "\n"+notes)
	}
}

// endLine ends the line on which a terminal has printed "^C", so that the prompt of the
// shell gets one of its own.
func (o *watchOutput) endLine() {
	if o.app.Terminal.StdoutIsTTY {
		fmt.Fprintln(o.app.Stdout)
	}
}

// commandLine is the command with its flags, apart from --watch.
func commandLine(cmd *cobra.Command) string {
	words, args := []string{cmd.CommandPath()}, cmd.Flags().Args()
	cmd.Flags().Visit(func(flag *pflag.Flag) {
		lists, placed := flag.Value.(*trackLists)
		switch {
		case flag.Name == watchFlagName:
		case placed: // its place among the arguments counts
			args = lists.placeAmong(args)
		case flag.Value.Type() != "bool":
			words = append(words, "--"+flag.Name, flag.Value.String())
		case flag.Value.String() == "true":
			words = append(words, "--"+flag.Name)
		default:
			words = append(words, "--"+flag.Name+"="+flag.Value.String())
		}
	})
	return strings.Join(append(words, args...), " ")
}
