package edictcli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/edictlabs/edict-cli/internal/edictcli/configfile"
	"github.com/edictlabs/edict-cli/internal/edictcli/hook"
	"github.com/edictlabs/edict-cli/internal/edictcli/hooksetup"
)

const hookUsage = `Usage:
  edict hook [--client NAME]
  edict hook install   [--client NAME] [--workspace DIR] [--dry-run]
  edict hook uninstall [--client NAME] [--workspace DIR] [--dry-run]

edict hook is the hook your coding agent client runs before each shell
command. It reads one hook event as JSON on stdin. When the command runs
a cloud or infrastructure tool, it answers with the client's deny
decision, whose reason tells the agent to use the Edict MCP tool
%s instead, or edict request when that tool is not available, so
a person approves the change and Edict runs it. edict itself is never
steered.
Every other event gets no decision and the client's normal permission
flow applies. --client picks the client's event format (default
claude-code).

Steered tools: %s.
Local-only forms are left alone: version and help, terraform and tofu fmt
and validate, helm lint and template, kubectl version --client.

This is steering, not a security boundary. What keeps your cloud safe is
that agents hold no cloud credentials; this hook points them at the right
path. Input the hook cannot read gets no decision and a note on stderr.
No decision leaves the client's own approval in charge. In Claude Code,
Codex and VS Code it is an empty answer. Cursor needs an answer for every
command, so there it is {"permission": "allow"}, which Cursor does not
treat as approval (see Cursor below).

install adds the hook to the client's config and uninstall removes it.
Without --client, both act on every client that looks installed. VS
Code's hook is a file in the repository, so install writes it only with
--client vscode or after you say yes at a terminal. Both leave every
other hook and setting in the file as it was, back the
file up next to itself (NAME.edict-backup-TIMESTAMP) before changing it
and keep only the %d newest of those backups, do nothing when there is
nothing to change, and print the change as a diff with other hooks'
string values shown as <redacted>. Running install again replaces the
whole edict hook entry with the standard one: changes you made to that
entry by hand are not kept. The backup made before that change has them
until newer backups push it out. A file with comments is refused rather
than rewritten.
The hook command written is "edict hook --client NAME", so edict must be
on the PATH the client runs hooks with.

Clients, the file written, and whether the client fails closed (blocks
the shell command when the hook is missing, crashes or times out):
%s
Claude Code: "onFailure": "block" needs Claude Code v2.1.295 or later.
Without it, a hook that is missing, crashes or times out does not block
the call, so the Bash command runs unsteered.

Codex: Codex skips a new or changed hook until you trust it in /hooks,
and has no fail-closed option. Admins can deploy the hook for everyone as
a managed hook in requirements.toml (/etc/codex/requirements.toml on
macOS and Linux, %%ProgramData%%\OpenAI\Codex\requirements.toml on
Windows, or the Agent Security policy). Managed hooks are trusted by
policy and users cannot disable them; they still do not fail closed.
Install edict under managed_dir and point the command at it:

  allow_managed_hooks_only = true  # optional: ignore user and project hooks

  [features]
  hooks = true

  [hooks]
  managed_dir = "/opt/edict/bin"

  [[hooks.PreToolUse]]
  matcher = "^Bash$"

  [[hooks.PreToolUse.hooks]]
  type = "command"
  command = "/opt/edict/bin/edict hook --client codex"
  timeout = 10

Cursor: the hook answers "allow" when it has no decision, because with
failClosed an empty answer blocks the command. Cursor's allow does not
override its own approval or allowlist; only deny takes effect.

VS Code: hooks are in preview. The hook goes in the repository's
.github/hooks/edict.json, which both of VS Code's agent harnesses read;
commit it to share it. --workspace names the repository (default: the
repository holding the current directory).

Flags:
      --client NAME    %s
      --workspace DIR  Repository for VS Code (install and uninstall)
      --dry-run        Print the change as a diff and write nothing
  -h, --help           Show this help

Exit codes, running the hook: 0 with or without a decision, 1 on a usage
error or an answer that could not be written, 2 to deny with the reason
on stderr (VS Code always; the other clients only when their JSON answer
could not be written). install and uninstall: 0 on success, 1 on a usage
error or failure.
`

func hookHelp() string {
	var rows strings.Builder
	const pad = "               "
	for _, c := range hooksetup.Clients {
		fmt.Fprintf(&rows, "  %-12s %s", c.ID, wrap(c.Where, pad)[len(pad):])
		rows.WriteString(wrap("Fails closed: "+c.FailClosed+".", pad))
	}
	return fmt.Sprintf(hookUsage, hook.MCPToolRequestChange, strings.Join(hook.SteeredTools(), ", "),
		configfile.MaxBackups, rows.String(), strings.Join(hooksetup.ClientIDs(), ", "))
}

// helpWidth is the column help text wraps at.
const helpWidth = 76

// wrap breaks s into lines of at most helpWidth columns where it can,
// each starting with prefix and ending in a newline.
func wrap(s, prefix string) string {
	var b strings.Builder
	line := prefix
	for _, word := range strings.Fields(s) {
		if line != prefix && len(line)+1+len(word) > helpWidth {
			b.WriteString(line + "\n")
			line = prefix
		}
		if line != prefix {
			line += " "
		}
		line += word
	}
	b.WriteString(line + "\n")
	return b.String()
}

// hookAdapters are the per-client hook runners.
var hookAdapters = map[string]func(io.Reader, io.Writer, io.Writer) int{
	"claude-code": hook.RunClaudeCode,
	"codex":       hook.RunCodex,
	"cursor":      hook.RunCursor,
	"vscode":      hook.RunVSCode,
}

func runHook(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) > 0 && (args[0] == "install" || args[0] == "uninstall") {
		return runHookChange(args[0], args[1:], stdin, stdout, stderr)
	}
	fs := flag.NewFlagSet("edict hook", flag.ContinueOnError)
	fs.SetOutput(stderr)
	// Usage is printed here rather than by flag, so help goes to stdout
	// and only errors go to stderr.
	fs.Usage = func() {}
	client := fs.String("client", "claude-code", "")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return emit(stdout, hookHelp())
		}
		// flag has already printed the error itself.
		return usageError(stderr, hookHelp())
	}
	if fs.NArg() > 0 {
		return usageError(stderr, fmt.Sprintf("edict hook: unexpected argument %q\n", fs.Arg(0)))
	}
	run, ok := hookAdapters[*client]
	if !ok {
		return usageError(stderr, fmt.Sprintf("edict hook: unknown client %q; supported: %s\n", *client, strings.Join(hooksetup.ClientIDs(), ", ")))
	}
	return run(stdin, stdout, stderr)
}

func runHookChange(verb string, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("edict hook "+verb, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {}
	client := fs.String("client", "", "")
	workspace := fs.String("workspace", "", "")
	dryRun := fs.Bool("dry-run", false, "")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return emit(stdout, hookHelp())
		}
		return usageError(stderr, hookHelp())
	}
	if fs.NArg() > 0 {
		return usageError(stderr, fmt.Sprintf("edict hook %s: unexpected argument %q\n", verb, fs.Arg(0)))
	}
	if *client != "" {
		if _, ok := hooksetup.ClientByID(*client); !ok {
			return usageError(stderr, fmt.Sprintf("edict hook %s: unknown client %q; supported: %s\n", verb, *client, strings.Join(hooksetup.ClientIDs(), ", ")))
		}
	}
	loc, err := hookLocations(*workspace)
	if err != nil {
		return failure(stderr, "edict hook %s: %v\n", verb, err)
	}
	var clients []string
	if *client != "" {
		clients = []string{*client}
	}
	return changeHooks("edict hook "+verb, verb == "install", clients, loc, *dryRun, stdin, stdout, stderr)
}

// changeHooks installs or removes the hook for each named client, or for
// every client that looks installed when none is named, and prints each
// result. It returns the exit code.
//
// A hook that is a file in the repository (VS Code's) is changed, on
// install or uninstall, only when named with --client or after a yes at a
// terminal.
func changeHooks(cmd string, installing bool, ids []string, loc hooksetup.Locations, dryRun bool, stdin io.Reader, stdout, stderr io.Writer) int {
	var notes []string
	if len(ids) == 0 {
		found, skipped := hooksetup.Detect(loc)
		if len(found) == 0 && len(skipped) == 0 {
			return usageError(stderr, fmt.Sprintf("%s: no supported agent client found; name one with --client (%s)\n", cmd, strings.Join(hooksetup.ClientIDs(), ", ")))
		}
		notes = skipped
		for _, c := range found {
			if c.RepositoryFile && !dryRun {
				verb := map[bool]string{true: "write", false: "remove"}[installing]
				if !atTerminal(stdin, stdout) {
					notes = append(notes, fmt.Sprintf("%s: skipped; its hook is a file in the repository. Use --client %s to %s it.", c.Name, c.ID, verb))
					continue
				}
				path, err := c.Path(loc)
				if err != nil {
					notes = append(notes, fmt.Sprintf("%s: skipped: %v", c.Name, err))
					continue
				}
				q := fmt.Sprintf("%s: %s the hook file %s in the repository?", c.Name, verb, path)
				if yes, err := askYes(stdin, stdout, q); err != nil || !yes {
					notes = append(notes, fmt.Sprintf("%s: skipped. Use --client %s to %s it.", c.Name, c.ID, verb))
					continue
				}
			}
			ids = append(ids, c.ID)
		}
	}
	code := hook.ExitOK
	for i, id := range ids {
		if i > 0 {
			code = max(code, emit(stdout, "\n"))
		}
		opts := hooksetup.Options{Client: id, DryRun: dryRun, Loc: loc}
		var o hooksetup.Outcome
		var err error
		if installing {
			o, err = hooksetup.Install(opts)
		} else {
			o, err = hooksetup.Uninstall(opts)
		}
		if err != nil {
			// Report this client on stderr, exit 1 as before, and go on
			// with the others.
			code = max(code, emit(stderr, fmt.Sprintf("%s: %s: %v\n", cmd, id, err)), hook.ExitError)
			continue
		}
		ok, err := hooksetup.Render(stdout, o, dryRun, installing)
		if err != nil {
			return failure(stderr, "%s: could not write the result: %v\n", cmd, err)
		}
		if !ok {
			code = hook.ExitError
		}
		if o.PruneErr != nil {
			code = max(code, emit(stderr, backupWarning(cmd, o.Client.Name, o.PruneErr)))
		}
	}
	for _, n := range notes {
		code = max(code, emit(stdout, "\n"+n+"\n"))
	}
	if installing && !dryRun && len(ids) > 0 {
		if _, err := exec.LookPath("edict"); err != nil {
			code = max(code, emit(stderr, cmd+": warning: edict is not on this shell's PATH, so the client "+
				"cannot run the hook until it is. Clients that fail closed then block every shell command; the others "+
				"run commands unsteered.\n"))
		}
	}
	return code
}

// hookLocations finds the directories hook configs live under. The
// workspace is the --workspace directory, else the repository holding the
// current directory, else none (only VS Code needs one).
func hookLocations(workspace string) (hooksetup.Locations, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return hooksetup.Locations{}, fmt.Errorf("home directory not found: %w", err)
	}
	loc := hooksetup.Locations{Home: home, ClaudeConfigDir: os.Getenv("CLAUDE_CONFIG_DIR"), CodexHome: os.Getenv("CODEX_HOME")}
	if dir, err := os.UserConfigDir(); err == nil {
		loc.ConfigDir = dir
	}
	if workspace != "" {
		abs, err := filepath.Abs(workspace)
		if err != nil {
			return loc, fmt.Errorf("--workspace %q: %w", workspace, err)
		}
		fi, err := os.Stat(abs)
		if err != nil {
			return loc, fmt.Errorf("--workspace %q: %w", workspace, err)
		}
		if !fi.IsDir() {
			return loc, fmt.Errorf("--workspace %q is not a directory", workspace)
		}
		loc.Workspace = abs
		return loc, nil
	}
	wd, err := os.Getwd()
	if err != nil {
		return loc, fmt.Errorf("current directory not found (pass --workspace): %w", err)
	}
	loc.Workspace = hooksetup.FindWorkspace(wd)
	return loc, nil
}
