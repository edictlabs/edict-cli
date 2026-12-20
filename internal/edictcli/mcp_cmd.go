package edictcli

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/edictlabs/edict-cli/internal/edictcli/configfile"
	"github.com/edictlabs/edict-cli/internal/edictcli/hook"
	"github.com/edictlabs/edict-cli/internal/edictcli/mcpsetup"
)

const mcpUsage = `Usage:
  edict mcp install   [--client NAMES] [--url URL] [--dry-run]
  edict mcp uninstall [--client NAMES] [--dry-run]

install adds the Edict MCP server, named "edict", to your MCP clients.
The entry is the server's URL and nothing else: the first time a client
connects, it opens your browser to sign in to Edict and keeps the token
in its own store. No token is written to any file.

uninstall removes that entry and nothing else.

Codex keeps its config in TOML, so for Codex edict runs
"codex mcp add edict --url URL" and "codex mcp remove edict" instead of
editing the file; the backups below do not apply to it. Codex signs you
in to Edict as soon as the entry is added, so a browser opens then.

Clients and the files written:
%s
Without --client, every client that looks installed is configured.

Both commands leave every other server and setting in the file as it
was, back the file up next to itself (NAME.edict-backup-TIMESTAMP)
before changing it and keep only the %d newest of those backups, and do
nothing when there is nothing to change. Running install again replaces
the whole edict entry with the standard one: fields you added to it by
hand, such as headers or env, are not kept. The backup made before that
change has them until newer backups push it out. A file with comments is
refused rather than rewritten.

Flags:
      --client NAMES  Comma-separated clients: %s
      --url URL       Edict origin (install only). Default: $EDICT_URL,
                      else %s
      --dry-run       Print the change as a diff and write nothing. Diffs
                      show other entries' string values as <redacted>.
  -h, --help          Show this help

Exit codes: 0 when every client succeeded, 1 on a usage error or when
any client failed.
`

func mcpHelp() string {
	var rows strings.Builder
	for _, c := range mcpsetup.Clients {
		fmt.Fprintf(&rows, "  %-15s %s\n", c.ID, c.Where)
	}
	return fmt.Sprintf(mcpUsage, rows.String(), configfile.MaxBackups, strings.Join(mcpsetup.ClientIDs(), ", "), mcpsetup.DefaultBaseURL)
}

func runMCP(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		return usageError(stderr, mcpHelp())
	}
	switch args[0] {
	case "-h", "--help", "help":
		return emit(stdout, mcpHelp())
	case "install", "uninstall":
		return runMCPChange(args[0], args[1:], stdin, stdout, stderr)
	default:
		return usageError(stderr, fmt.Sprintf("edict mcp: unknown command %q\n\n%s", args[0], mcpHelp()))
	}
}

func runMCPChange(verb string, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("edict mcp "+verb, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {}
	clients := fs.String("client", "", "")
	dryRun := fs.Bool("dry-run", false, "")
	var base *string
	if verb == "install" {
		base = fs.String("url", "", "")
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return emit(stdout, mcpHelp())
		}
		return usageError(stderr, mcpHelp())
	}
	if fs.NArg() > 0 {
		return usageError(stderr, fmt.Sprintf("edict mcp %s: unexpected argument %q\n", verb, fs.Arg(0)))
	}

	loc, err := locations()
	if err != nil {
		return failure(stderr, "edict mcp %s: %v\n", verb, err)
	}
	opts := mcpsetup.Options{Clients: splitList(*clients), DryRun: *dryRun, Loc: loc, ClientOutput: stderr,
		Interactive: atTerminal(stdin, stdout)}
	var outcomes []mcpsetup.Outcome
	if verb == "install" {
		origin := *base
		if origin == "" {
			origin = os.Getenv("EDICT_URL")
		}
		if origin == "" {
			origin = mcpsetup.DefaultBaseURL
		}
		opts.MCPURL, err = mcpsetup.MCPURL(origin)
		if err != nil {
			return usageError(stderr, fmt.Sprintf("edict mcp install: %v\n", err))
		}
		outcomes, err = mcpsetup.Install(opts)
	} else {
		outcomes, err = mcpsetup.Uninstall(opts)
	}
	if err != nil {
		return usageError(stderr, fmt.Sprintf("edict mcp %s: %v\n", verb, err))
	}
	ok, err := mcpsetup.Render(stdout, outcomes, opts.DryRun)
	if err != nil {
		return failure(stderr, "edict mcp %s: could not write the result: %v\n", verb, err)
	}
	code := hook.ExitOK
	if !ok {
		code = hook.ExitError
	}
	var warnings strings.Builder
	for _, o := range outcomes {
		if o.PruneErr != nil {
			warnings.WriteString(backupWarning("edict mcp "+verb, o.Client.Name, o.PruneErr))
		}
	}
	if warnings.Len() > 0 {
		code = max(code, emit(stderr, warnings.String()))
	}
	return code
}

// backupWarning reports that a change was written but edict could not
// remove all the older backups it keeps beyond configfile.MaxBackups. It
// is a warning, like the hook installer's PATH warning, not a failure: the
// config file already holds the change, and failing would invite a re-run
// that makes one more backup. It is not silent either, because those
// backups can hold copies of other servers' tokens.
func backupWarning(cmd, client string, err error) string {
	return fmt.Sprintf("%s: warning: %s: the change was written, but older edict backups could not all be removed, "+
		"so more than %d may remain; they can hold copies of other servers' tokens, so delete them by hand: %v\n",
		cmd, client, configfile.MaxBackups, err)
}

// locations finds the directories client configs live under. Without a
// user config directory, the clients that live there report it and the
// others still work.
func locations() (mcpsetup.Locations, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return mcpsetup.Locations{}, fmt.Errorf("home directory not found: %w", err)
	}
	loc := mcpsetup.Locations{Home: home, ClaudeConfigDir: os.Getenv("CLAUDE_CONFIG_DIR"), CodexHome: os.Getenv("CODEX_HOME")}
	if dir, err := os.UserConfigDir(); err == nil {
		loc.ConfigDir = dir
	}
	return loc, nil
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// testTerminal makes tests treat their buffers as a terminal.
var testTerminal = false

// atTerminal reports whether a person is at a terminal: stdin and stdout
// are both one.
func atTerminal(stdin io.Reader, stdout io.Writer) bool {
	if testTerminal {
		return true
	}
	in, inOK := stdin.(*os.File)
	out, outOK := stdout.(*os.File)
	return inOK && outOK && charDevice(in) && charDevice(out)
}

func charDevice(f *os.File) bool {
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// answers reads answers from stdin. One reader serves the whole run, so
// an answer typed ahead is not lost between two questions.
var answers struct {
	src io.Reader
	r   *bufio.Reader
}

// askYes asks a yes or no question; only y or yes is yes.
func askYes(stdin io.Reader, stdout io.Writer, question string) (bool, error) {
	if _, err := io.WriteString(stdout, question+" [y/N]: "); err != nil {
		return false, err
	}
	if answers.src != stdin {
		answers.src, answers.r = stdin, bufio.NewReader(stdin)
	}
	line, err := answers.r.ReadString('\n')
	if err != nil && line == "" {
		return false, err
	}
	a := strings.ToLower(strings.TrimSpace(line))
	return a == "y" || a == "yes", nil
}

// failure writes a message to stderr and exits 1.
func failure(stderr io.Writer, format string, args ...any) int {
	return max(emit(stderr, fmt.Sprintf(format, args...)), hook.ExitError)
}
