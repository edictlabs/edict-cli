package edictcli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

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

Clients and the files written:
%s
Without --client, every client that looks installed is configured.

Both commands leave every other server and setting in the file as it
was, back the file up next to itself (NAME.edict-backup-TIMESTAMP)
before changing it, and do nothing when there is nothing to change, so
running them again is safe. A file with comments is refused rather than
rewritten.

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
	return fmt.Sprintf(mcpUsage, rows.String(), strings.Join(mcpsetup.ClientIDs(), ", "), mcpsetup.DefaultBaseURL)
}

func runMCP(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		return usageError(stderr, mcpHelp())
	}
	switch args[0] {
	case "-h", "--help", "help":
		return emit(stdout, mcpHelp())
	case "install", "uninstall":
		return runMCPChange(args[0], args[1:], stdout, stderr)
	default:
		return usageError(stderr, fmt.Sprintf("edict mcp: unknown command %q\n\n%s", args[0], mcpHelp()))
	}
}

func runMCPChange(verb string, args []string, stdout, stderr io.Writer) int {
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
	opts := mcpsetup.Options{Clients: splitList(*clients), DryRun: *dryRun, Loc: loc}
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
	if !ok {
		return hook.ExitError
	}
	return hook.ExitOK
}

// locations finds the directories client configs live under. Without a
// user config directory, the clients that live there report it and the
// others still work.
func locations() (mcpsetup.Locations, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return mcpsetup.Locations{}, fmt.Errorf("home directory not found: %w", err)
	}
	loc := mcpsetup.Locations{Home: home, ClaudeConfigDir: os.Getenv("CLAUDE_CONFIG_DIR")}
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

// failure writes a message to stderr and exits 1.
func failure(stderr io.Writer, format string, args ...any) int {
	return max(emit(stderr, fmt.Sprintf(format, args...)), hook.ExitError)
}
