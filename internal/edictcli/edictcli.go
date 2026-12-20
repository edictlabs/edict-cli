// Package edictcli is the command root of the edict developer CLI: the
// binary developers install next to their coding agents. It runs
// on developer machines, never in the server images, and talks to no
// Edict service on its own; each subcommand documents what it reads and
// writes.
package edictcli

import (
	"fmt"
	"io"

	"github.com/edictlabs/edict-cli/internal/edictcli/hook"
)

const usage = `edict is the Edict developer CLI.

Usage:
  edict <command> [flags]

Commands:
  connect       Set up Edict in your coding agents: MCP server and hook
  doctor        Check this machine's Edict setup and say how to fix it
  preflight     Check whether this machine holds cloud credentials (none found or governed path)
  mcp           Add or remove the Edict MCP server in your MCP clients
  hook          Coding-agent hook: steer raw cloud commands to Edict; install it in a client
  login         Sign the CLI in to Edict in your browser
  logout        Delete this machine's Edict sign-in
  whoami        Show who the CLI is signed in as
  status        Follow a change request; without an ID, choose one of yours
  pending       List changes waiting for your approval
  receipt       Show a receipt; without an ID, choose a recent one
  environments  List environments, or show one by name
  request       Ask Edict for a change (approved by a person in the web app)
  undo          Ask Edict to undo an executed change
  open          Open a change's page in the web app
  version       Print the version

Flags:
  -h, --help     Show this help
  -v, --version  Print the version

Agents: pass --json. edict also notices when a coding agent runs it (or
EDICT_AGENT=1 is set) and then never prompts, animates or colours, and
prints the choices as JSON when an ID is missing. EDICT_INTERACTIVE=1
brings the interactive views back for a person whose shell looks like an
agent's. A prompt nobody answers for 30 seconds prints its choices and
exits 3.

Run "edict <command> --help" for details on a command.
`

// ReleaseVersion is the edict release this binary was built as, without the
// tag's "edict-v" prefix (for example "1.2.0"). The release build sets it at
// link time from the edict-v* tag:
//
//	-X github.com/edictlabs/edict-cli/internal/edictcli.ReleaseVersion=1.2.0
//
// scripts/edict-dist.sh is the one place that does, for the release
// workflow and make edict-dist alike. Any other build reports "dev".
var ReleaseVersion = "dev"

// CommitSHA and BuildTime are the source commit and UTC build time the
// binary was built from, set at link time the same way:
//
//	-X github.com/edictlabs/edict-cli/internal/edictcli.CommitSHA=abc1234
//	-X github.com/edictlabs/edict-cli/internal/edictcli.BuildTime=2026-11-04T00:00:00Z
//
// They are edict's own, like ReleaseVersion, so the CLI builds from its own
// packages alone; cmd/edict's TestEdictLinksOnlyCLIPackages enforces that. Empty means the build did not record them.
var (
	CommitSHA string
	BuildTime string
)

// Version is the version line edict prints: the release version, then the
// commit and build time when the build recorded them.
func Version() string {
	v := "edict " + ReleaseVersion
	switch {
	case CommitSHA != "" && BuildTime != "":
		v += fmt.Sprintf(" (commit %s, built %s)", CommitSHA, BuildTime)
	case CommitSHA != "":
		v += fmt.Sprintf(" (commit %s)", CommitSHA)
	case BuildTime != "":
		v += fmt.Sprintf(" (built %s)", BuildTime)
	default:
		v += " (unlabeled local build)"
	}
	return v
}

// Run executes edict with args (without the program name) and returns the
// process exit code.
func Run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		return usageError(stderr, usage)
	}
	switch args[0] {
	case "-h", "--help", "help":
		return emit(stdout, usage)
	case "-v", "--version", "version":
		return emit(stdout, Version()+"\n")
	case "hook":
		return runHook(args[1:], stdin, stdout, stderr)
	case "preflight":
		return runPreflight(args[1:], stdout, stderr)
	case "mcp":
		return runMCP(args[1:], stdin, stdout, stderr)
	case "connect":
		return runConnect(args[1:], stdin, stdout, stderr)
	case "doctor":
		return runDoctor(args[1:], stdout, stderr)
	case "login":
		return runLogin(args[1:], stdout, stderr)
	case "logout":
		return runLogout(args[1:], stdout, stderr)
	case "whoami":
		return runWhoami(args[1:], stdout, stderr)
	case "status":
		return runStatus(args[1:], stdin, stdout, stderr)
	case "pending":
		return runPending(args[1:], stdin, stdout, stderr)
	case "receipt":
		return runReceipt(args[1:], stdin, stdout, stderr)
	case "environments":
		return runEnvironments(args[1:], stdin, stdout, stderr)
	case "request":
		return runRequest(args[1:], stdin, stdout, stderr)
	case "undo":
		return runUndo(args[1:], stdin, stdout, stderr)
	case "open":
		return runOpen(args[1:], stdin, stdout, stderr)
	default:
		return usageError(stderr, fmt.Sprintf("edict: unknown command %q\n\n%s", args[0], usage))
	}
}

// emit writes requested output. Output the user asked for that never
// arrived is a failure, so a failed write exits 1.
func emit(w io.Writer, s string) int {
	if _, err := io.WriteString(w, s); err != nil {
		return hook.ExitError
	}
	return hook.ExitOK
}

// usageError writes a usage message and exits 1. It never exits 2: the
// hook clients read 2 as "block this tool call".
func usageError(stderr io.Writer, s string) int {
	// A usage error exits 1 whether or not the message reaches stderr:
	// emit can only make the code 1, never lower it.
	return max(emit(stderr, s), hook.ExitError)
}
