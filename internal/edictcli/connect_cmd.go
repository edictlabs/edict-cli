package edictcli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/edictlabs/edict-cli/internal/edictcli/auth"
	"github.com/edictlabs/edict-cli/internal/edictcli/hook"
	"github.com/edictlabs/edict-cli/internal/edictcli/hooksetup"
	"github.com/edictlabs/edict-cli/internal/edictcli/mcpsetup"
)

const connectUsage = `Usage:
  edict connect [--client NAMES] [--url URL] [--dry-run] [--no-login]

connect sets up Edict in your coding agents in one step. For each agent
it adds the Edict MCP server (as edict mcp install does) and the edict
hook (as edict hook install does). Without --client it sets up every
agent that looks installed. Then it signs the edict CLI in (as edict
login does), so agents can use edict when the MCP tools are not
available. --no-login skips that; so does being signed in already.
Without a terminal it prints the edict login command to run instead.

Agents: %s.
Claude Desktop gets the MCP server only (it has no hooks). VS Code's
hook is a file in the repository holding the current directory, so it
is written only with --client vscode or after you say yes at a terminal.
Codex signs you in when its server is added, so without a terminal
connect prints the command to run instead.

Each agent signs you in to Edict in your browser the first time it
connects (Codex does it when the server is added). edict itself writes
no token anywhere.

Flags:
      --client NAMES  Comma-separated agents (default: every one found)
      --url URL       Edict origin. Default: $EDICT_URL, else
                      %s
      --dry-run       Print the changes and write nothing
      --no-login      Do not sign the CLI in
  -h, --help          Show this help

Run "edict mcp --help" and "edict hook --help" for what each step writes.

Exit codes: 0 when every step succeeded, 1 on a usage error or when any
step failed.
`

func connectHelp() string {
	return fmt.Sprintf(connectUsage, strings.Join(connectClientIDs(), ", "), mcpsetup.DefaultBaseURL)
}

// connectClientIDs are the agents connect knows: the MCP clients and the
// hook clients, each once, in that order.
func connectClientIDs() []string {
	ids := mcpsetup.ClientIDs()
	for _, id := range hooksetup.ClientIDs() {
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}

func runConnect(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("edict connect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {}
	clients := fs.String("client", "", "")
	base := fs.String("url", "", "")
	dryRun := fs.Bool("dry-run", false, "")
	noLogin := fs.Bool("no-login", false, "")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return emit(stdout, connectHelp())
		}
		return usageError(stderr, connectHelp())
	}
	if fs.NArg() > 0 {
		return usageError(stderr, fmt.Sprintf("edict connect: unexpected argument %q\n", fs.Arg(0)))
	}
	named := splitList(*clients)
	var mcpIDs, hookIDs []string
	for _, id := range named {
		_, isHook := hooksetup.ClientByID(id)
		isMCP := slices.Contains(mcpsetup.ClientIDs(), id)
		if !isHook && !isMCP {
			return usageError(stderr, fmt.Sprintf("edict connect: unknown agent %q; supported: %s\n", id, strings.Join(connectClientIDs(), ", ")))
		}
		if isMCP && !slices.Contains(mcpIDs, id) {
			mcpIDs = append(mcpIDs, id)
		}
		if isHook && !slices.Contains(hookIDs, id) {
			hookIDs = append(hookIDs, id)
		}
	}
	origin := *base
	if origin == "" {
		origin = os.Getenv("EDICT_URL")
	}
	if origin == "" {
		origin = mcpsetup.DefaultBaseURL
	}
	mcpURL, err := mcpsetup.MCPURL(origin)
	if err != nil {
		return usageError(stderr, fmt.Sprintf("edict connect: %v\n", err))
	}
	mcpLoc, err := locations()
	if err != nil {
		return failure(stderr, "edict connect: %v\n", err)
	}
	hookLoc, err := hookLocations("")
	if err != nil {
		return failure(stderr, "edict connect: %v\n", err)
	}

	// Without --client, each step takes the agents it finds; connect fails
	// only when neither step finds any.
	doMCP, doHooks := len(mcpIDs) > 0, len(hookIDs) > 0
	if len(named) == 0 {
		_, mcpErr := mcpsetup.Select(nil, mcpLoc)
		if mcpErr != nil && !errors.Is(mcpErr, mcpsetup.ErrNoClient) {
			return failure(stderr, "edict connect: %v\n", mcpErr)
		}
		found, skipped := hooksetup.Detect(hookLoc)
		doMCP, doHooks = mcpErr == nil, len(found) > 0 || len(skipped) > 0
		if !doMCP && !doHooks {
			return usageError(stderr, fmt.Sprintf("edict connect: no supported agent found; name one with --client (%s)\n", strings.Join(connectClientIDs(), ", ")))
		}
	}

	code := hook.ExitOK
	if doMCP {
		code = max(code, emit(stdout, "Edict MCP server\n\n"))
		opts := mcpsetup.Options{Clients: mcpIDs, MCPURL: mcpURL, DryRun: *dryRun, Loc: mcpLoc, ClientOutput: stderr,
			Interactive: atTerminal(stdin, stdout)}
		outcomes, err := mcpsetup.Install(opts)
		if err != nil {
			return usageError(stderr, fmt.Sprintf("edict connect: %v\n", err))
		}
		ok, err := mcpsetup.Render(stdout, outcomes, *dryRun)
		if err != nil {
			return failure(stderr, "edict connect: could not write the result: %v\n", err)
		}
		if !ok {
			code = hook.ExitError
		}
		for _, o := range outcomes {
			if o.PruneErr != nil {
				code = max(code, emit(stderr, backupWarning("edict connect", o.Client.Name, o.PruneErr)))
			}
		}
	}
	if doHooks {
		if doMCP {
			code = max(code, emit(stdout, "\n"))
		}
		code = max(code, emit(stdout, "Edict hook\n\n"))
		code = max(code, changeHooks("edict connect", true, hookIDs, hookLoc, *dryRun, stdin, stdout, stderr))
	}
	if *noLogin {
		return code
	}
	signInOrigin, _ := strings.CutSuffix(mcpURL, mcpsetup.MCPPath)
	code = max(code, emit(stdout, "\nedict CLI sign-in\n\n"))
	r, err := auth.Load(credentials, signInOrigin)
	switch {
	case err != nil && !errors.Is(err, auth.ErrSignedOut):
		// A store edict cannot read is not the same as no sign-in.
		return max(code, failure(stderr, "edict connect: could not read the sign-in: %s\n", cleanText(err.Error())))
	case err == nil && signInUsable(r):
		return max(code, emit(stdout, fmt.Sprintf("Already signed in to %s as %s.\n", signInOrigin, who(stateOf(r)))))
	}
	if *dryRun {
		return max(code, emit(stdout, "Would sign in to "+signInOrigin+" ("+loginCommand(signInOrigin)+").\n"))
	}
	if !atTerminal(stdin, stdout) {
		// Signing in needs a person in a browser.
		return max(code, emit(stdout, "Not signed in. At a terminal, run: "+loginCommand(signInOrigin)+"\n"))
	}
	return max(code, runLogin([]string{"--url", signInOrigin}, stdout, stderr))
}

// loginCommand is the edict login command for origin, with --url only
// when it is not the default.
func loginCommand(origin string) string {
	if origin == mcpsetup.DefaultBaseURL {
		return "edict login"
	}
	return "edict login --url " + origin
}
