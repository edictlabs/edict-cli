package mcpsetup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"
	"unicode"
)

// Runner runs a client's own command. out receives what the command prints
// while it runs; the return value is its captured standard output.
type Runner func(ctx context.Context, name string, args []string, out io.Writer) ([]byte, error)

// listTimeout bounds the commands that only read or remove an entry.
// Adding one has a longer bound, signInTimeout, because codex waits for the
// browser sign-in before it returns.
const listTimeout = 30 * time.Second

// execRunner runs the command on this machine. When out is set, the
// command's output goes there as it runs and nothing is captured.
func execRunner(ctx context.Context, name string, args []string, out io.Writer) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	if out != nil {
		cmd.Stdout, cmd.Stderr = out, out
		return nil, cmd.Run()
	}
	b, err := cmd.Output()
	var ee *exec.ExitError
	if errors.As(err, &ee) && len(ee.Stderr) > 0 {
		// Keep what codex said; "exit status 1" alone helps no one.
		err = fmt.Errorf("%w: %s", err, strings.TrimSpace(clean(string(ee.Stderr))))
	}
	return b, err
}

// codexServer is one entry of `codex mcp list --json`.
type codexServer struct {
	Name      string `json:"name"`
	Transport struct {
		URL string `json:"url"`
	} `json:"transport"`
}

// shellQuote quotes s for a POSIX shell, so a URL pasted from a hint runs
// as one argument.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// needsQuoting reports whether a shell would not read a as one plain word:
// it is empty, or holds whitespace, a control character or a character
// the shell treats specially.
func needsQuoting(a string) bool {
	if a == "" {
		return true
	}
	for _, r := range a {
		if unicode.IsSpace(r) || unicode.IsControl(r) || strings.ContainsRune("'\"$&;|<>()*?[]#~`\\!{}", r) {
			return true
		}
	}
	return false
}

// codexCommand returns the command line shown for a Codex change.
func codexCommand(args []string) string {
	s := "$ codex"
	for _, a := range args {
		if needsQuoting(a) {
			a = shellQuote(a)
		}
		s += " " + a
	}
	return s + "\n"
}

// codexEntry reads the edict entry through the codex CLI. It reports the
// entry's URL and whether there is one.
func codexEntry(run Runner) (string, bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), listTimeout)
	defer cancel()
	b, err := run(ctx, "codex", []string{"mcp", "list", "--json"}, nil)
	if err != nil {
		return "", false, fmt.Errorf("codex mcp list failed: %w", err)
	}
	var servers []codexServer
	if err := json.Unmarshal(b, &servers); err != nil {
		return "", false, fmt.Errorf("could not read the output of codex mcp list: %w", err)
	}
	for _, s := range servers {
		if s.Name == ServerName {
			return s.Transport.URL, true, nil
		}
	}
	return "", false, nil
}

// codexChange adds (install) or removes the edict entry with the codex
// CLI, which owns ~/.codex/config.toml.
func codexChange(c Client, opts Options, installing bool) Outcome {
	o := Outcome{Client: c, Path: c.path(opts.Loc)}
	run := opts.Run
	if run == nil {
		if _, err := exec.LookPath("codex"); err != nil {
			o.Status = Failed
			o.Message = "the codex command is not on your PATH; add it to your PATH and run this again"
			return o
		}
		run = execRunner
	}
	current, found, err := codexEntry(run)
	if err != nil {
		o.Status, o.Message = Failed, err.Error()
		return o
	}
	add := []string{"mcp", "add", ServerName, "--url", opts.MCPURL}
	remove := []string{"mcp", "remove", ServerName}
	var steps [][]string
	switch {
	case installing && found && current == opts.MCPURL:
		o.Status = Unchanged
		return o
	case installing && found:
		// codex mcp add replaces an entry of the same name in one write, so
		// the old entry stays if adding fails.
		o.Status, steps = Updated, [][]string{add}
	case installing:
		o.Status, steps = Added, [][]string{add}
	case found:
		o.Status, steps = Removed, [][]string{remove}
	default:
		o.Status = Absent
		return o
	}
	for _, s := range steps {
		o.Diff += codexCommand(s)
	}
	if opts.DryRun {
		return o
	}
	if installing && !opts.Interactive {
		// Adding makes Codex sign in through a browser, which needs a
		// person; without a terminal, say what to run instead.
		o.Status = Manual
		o.Message = "Codex signs you in when the server is added, which needs you at a terminal. Run: " +
			"codex mcp add " + ServerName + " --url " + shellQuote(opts.MCPURL)
		return o
	}
	for _, s := range steps {
		_, err := runStep(run, s, opts.ClientOutput)
		if err != nil {
			o.Status, o.Message = Failed, fmt.Sprintf("codex %s %s failed: %v", s[0], s[1], err)
			if s[1] == "add" {
				o.Message += "; if Codex added the entry but sign-in did not finish, run: codex mcp login edict"
			}
			return o
		}
	}
	// Check the result the way a reader would, as the file edits do.
	current, found, err = codexEntry(run)
	switch {
	case err != nil:
		o.Status, o.Message = Failed, err.Error()
	case installing && (!found || current != opts.MCPURL):
		o.Status, o.Message = Failed, "codex does not list the edict entry after adding it"
	case !installing && found:
		o.Status, o.Message = Failed, "codex still lists the edict entry after removing it"
	}
	return o
}

// signInTimeout bounds codex mcp add, which waits for the browser
// sign-in.
const signInTimeout = 10 * time.Minute

// runStep runs one codex command, bounded: removing quickly, adding long
// enough for a person to sign in.
func runStep(run Runner, args []string, out io.Writer) ([]byte, error) {
	limit := listTimeout
	if args[1] == "add" {
		limit = signInTimeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	return run(ctx, "codex", args, out)
}

// clean keeps a command's message to printable characters, at most 300.
func clean(s string) string {
	var b strings.Builder
	for _, r := range s {
		if b.Len() >= 300 {
			b.WriteString("...")
			break
		}
		if r == '\n' || r == '\t' {
			r = ' '
		}
		if r >= 0x20 && r != 0x7f && (r < 0x80 || r >= 0xa0) && !unicode.Is(unicode.Cf, r) && r != '\u2028' && r != '\u2029' {
			b.WriteRune(r)
		}
	}
	return b.String()
}
