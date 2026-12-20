package edictcli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"

	"github.com/charmbracelet/x/term"

	"github.com/edictlabs/edict-cli/internal/edictcli/lane"
	"github.com/edictlabs/edict-cli/internal/edictcli/tui"
)

// forceTerminal makes tests treat their buffers as a terminal.
var forceTerminal = false

// interactive reports whether edict may prompt: both stdin and stdout are a
// terminal, the caller did not ask for JSON, and no coding agent is
// running edict. Agents and pipes never get a prompt or an animation.
func interactive(stdin io.Reader, stdout io.Writer, asJSON bool) bool {
	if asJSON || agentMode() {
		return false
	}
	return forceTerminal || (isTerminal(stdin) && isTerminal(stdout))
}

func isTerminal(v any) bool {
	f, ok := v.(*os.File)
	// A terminal answers terminal queries; /dev/null and NUL are character
	// devices too, but not terminals.
	return ok && terminalFd(f.Fd())
}

// terminalFd reports whether a file descriptor is a terminal; tests
// replace it.
var terminalFd = term.IsTerminal

// boxStyle is rounded corners, or ASCII under NO_COLOR, EDICT_PLAIN, a dumb
// terminal or any output that is not a terminal.
func boxStyle(stdout io.Writer) lane.Box {
	if os.Getenv("NO_COLOR") != "" || plain() ||
		(!forceTerminal && !isTerminal(stdout)) {
		return lane.ASCII
	}
	return lane.Rounded
}

// plain reports whether output must be plain: EDICT_PLAIN, a terminal
// that cannot draw (TERM=dumb), or a coding agent running edict. Plain
// output is line by line, with numbered choices, no animation and no
// colour, which screen readers and agents both follow well.
func plain() bool {
	return os.Getenv("EDICT_PLAIN") != "" || os.Getenv("TERM") == "dumb" || agentMode()
}

// fullUI returns the terminal when edict may draw its interactive views:
// stdin and stdout are both a terminal and plain output was not asked for.
func fullUI(stdin io.Reader, stdout io.Writer) (in, out *os.File, ok bool) {
	in, inOK := stdin.(*os.File)
	out, outOK := stdout.(*os.File)
	if !inOK || !outOK || plain() || !isTerminal(in) || !isTerminal(out) {
		return nil, nil, false
	}
	return in, out, true
}

// theme is the colour set for this terminal, asked for once.
var theme = struct {
	once sync.Once
	t    tui.Theme
}{}

func themeFor(in, out *os.File) tui.Theme {
	theme.once.Do(func() { theme.t = tui.DetectTheme(in, out) })
	return theme.t
}

// choice is one row of a picker.
type choice struct {
	label    string
	disabled string // why it cannot be chosen; "" when it can
}

// pick shows a numbered list and reads the person's choice: a number picks,
// other text filters the list, an empty line cancels. It returns the index
// into choices, or -1 when cancelled, and errNoAnswer when nobody answers
// within promptTimeout.
func pick(stdin io.Reader, stdout io.Writer, title string, choices []choice) (int, error) {
	if tin, tout, ok := fullUI(stdin, stdout); ok {
		items := make([]tui.Item, len(choices))
		for i, c := range choices {
			items[i] = tui.Item{Title: c.label, Disabled: c.disabled}
		}
		i, err := tui.Pick(tin, tout, title, items, promptTimeout)
		if errors.Is(err, tui.ErrNoAnswer) {
			err = errNoAnswer
		}
		return i, err
	}
	filter := ""
	for {
		var shown []int
		for i, c := range choices {
			if filter == "" || strings.Contains(strings.ToLower(c.label), strings.ToLower(filter)) {
				shown = append(shown, i)
			}
		}
		var b strings.Builder
		fmt.Fprintf(&b, "%s\n", title)
		if filter != "" {
			fmt.Fprintf(&b, "  (matching %q)\n", filter)
		}
		for n, i := range shown {
			c := choices[i]
			if c.disabled != "" {
				fmt.Fprintf(&b, "  %2d  -  %s  [cannot choose: %s]\n", n+1, c.label, c.disabled)
			} else {
				fmt.Fprintf(&b, "  %2d     %s\n", n+1, c.label)
			}
		}
		if len(shown) == 0 {
			b.WriteString("  nothing matches\n")
		}
		b.WriteString("Number to choose, text to filter, Enter to cancel: ")
		if _, err := io.WriteString(stdout, b.String()); err != nil {
			return -1, err
		}
		line, err := readLine(stdin)
		switch {
		case errors.Is(err, io.EOF):
			return -1, nil
		case err != nil:
			return -1, err
		}
		answer := strings.TrimSpace(line)
		if answer == "" {
			return -1, nil
		}
		if n, err := strconv.Atoi(answer); err == nil {
			if n >= 1 && n <= len(shown) {
				if why := choices[shown[n-1]].disabled; why != "" {
					if _, err := fmt.Fprintf(stdout, "That one cannot be chosen: %s\n", why); err != nil {
						return -1, err
					}
					continue
				}
				return shown[n-1], nil
			}
			if _, err := fmt.Fprintf(stdout, "Choose a number from 1 to %d.\n", len(shown)); err != nil {
				return -1, err
			}
			continue
		}
		filter = answer
	}
}
