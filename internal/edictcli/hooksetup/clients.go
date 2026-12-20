package hooksetup

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/edictlabs/edict-cli/internal/edictcli/agents"
)

// Locations are the directories hook configs live under.
type Locations struct {
	// Home is the user's home directory.
	Home string
	// ClaudeConfigDir is $CLAUDE_CONFIG_DIR when set, which moves Claude
	// Code's ~/.claude directory, settings.json included
	// (https://code.claude.com/docs/en/claude-directory).
	ClaudeConfigDir string
	// CodexHome is $CODEX_HOME when set, the root of Codex's config
	// (https://learn.chatgpt.com/docs/config-file/environment-variables).
	CodexHome string
	// ConfigDir is os.UserConfigDir, where VS Code keeps its user
	// settings; "" when unknown.
	ConfigDir string
	// Workspace is the repository root for clients configured per
	// repository (VS Code), or "" when there is none.
	Workspace string
}

// Client is one coding agent client the installer configures.
type Client struct {
	// ID is the --client name.
	ID string
	// Name is the product name shown to the developer.
	Name string
	// Source is the documentation the location and format come from.
	Source string
	// Where says, for help text, what the installer writes.
	Where string
	// FailClosed says, for help text and install output, what happens to
	// a shell command when the hook is missing, crashes or times out.
	FailClosed string
	// Note is printed after a successful install: a step the developer
	// still has to take, or a limit they need to know.
	Note string

	// path returns the config file.
	path func(Locations) (string, error)
	// event is the key under "hooks" that holds the entry.
	event string
	// version, when non-zero, is the top-level "version" a new file gets.
	version int
	// owned means the file is edict's alone: uninstall removes it when
	// nothing but the version is left.
	owned bool
	// entry is the element added to hooks[event] for a hook command.
	entry func(command string) any
	// grouped means the element is a matcher group whose "hooks" array
	// holds the handler (Claude Code, Codex); otherwise the element is the
	// handler itself (Cursor, VS Code).
	grouped bool
	// RepositoryFile means the hook is a file in the repository, which
	// people commit: it is changed only when asked for by name or after a
	// yes.
	RepositoryFile bool

	// detect reports whether the client looks installed.
	detect func(Locations) bool
	// legacyCommands are earlier commands edict documented for this
	// client, recognised as edict's on uninstall and replaced on install.
	legacyCommands [][]string
}

// matcherGroup is the Claude Code and Codex element: a matcher and its
// handlers. Field order is the order written.
type matcherGroup struct {
	Matcher string `json:"matcher"`
	Hooks   []any  `json:"hooks"`
}

// claudeHandler is a Claude Code command hook with onFailure "block":
// a hook that cannot start, exits with a code other than 0 or 2, times
// out or prints invalid output blocks the call, as exit 2 does on
// PreToolUse (https://code.claude.com/docs/en/hooks, "Block the action
// when a hook fails"; Claude Code v2.1.295 or later).
type claudeHandler struct {
	Type      string `json:"type"`
	Command   string `json:"command"`
	Timeout   int    `json:"timeout"`
	OnFailure string `json:"onFailure"`
}

// codexHandler is a Codex command handler. Codex has no fail-closed
// option to set.
type codexHandler struct {
	Type    string `json:"type"`
	Command string `json:"command"`
	Timeout int    `json:"timeout"`
}

// cursorHandler is a Cursor hook definition with failClosed.
type cursorHandler struct {
	Command    string `json:"command"`
	Timeout    int    `json:"timeout"`
	FailClosed bool   `json:"failClosed"`
}

// vscodeHandler is a VS Code command hook. timeoutSec is the field the
// Copilot harness reads; the Local harness reads it when timeout is
// absent (https://code.visualstudio.com/docs/agents/reference/hooks-reference).
type vscodeHandler struct {
	Type       string `json:"type"`
	Command    string `json:"command"`
	TimeoutSec int    `json:"timeoutSec"`
}

// hookTimeout is the seconds a client waits for edict. The hook reads one
// event and runs no subprocess, so it answers in milliseconds; the bound
// only matters when something is wrong.
const hookTimeout = 10

// Clients are the supported clients, in the order they are configured.
var Clients = []Client{
	{
		ID:     "claude-code",
		Name:   "Claude Code",
		Source: "https://code.claude.com/docs/en/hooks",
		Where:  "~/.claude/settings.json (hooks.PreToolUse; under $CLAUDE_CONFIG_DIR when set)",
		FailClosed: "yes: onFailure \"block\" blocks the Bash call when the hook is missing, crashes or times out " +
			"(Claude Code v2.1.295 or later; older versions ignore it and run the call)",
		Note: "Restart Claude Code sessions to pick up the hook.",
		path: func(l Locations) (string, error) {
			if l.ClaudeConfigDir != "" {
				return filepath.Join(l.ClaudeConfigDir, "settings.json"), nil
			}
			return filepath.Join(l.Home, ".claude", "settings.json"), nil
		},
		detect:  func(l Locations) bool { return agents.ClaudeCode(l.paths()) },
		event:   "PreToolUse",
		grouped: true,
		entry: func(cmd string) any {
			return matcherGroup{Matcher: "Bash", Hooks: []any{claudeHandler{Type: "command", Command: cmd, Timeout: hookTimeout, OnFailure: "block"}}}
		},
		// "edict hook" with no --client is what edict hook --help showed
		// before the installer existed.
		legacyCommands: [][]string{{"hook"}},
	},
	{
		ID:     "codex",
		Name:   "Codex",
		Source: "https://learn.chatgpt.com/docs/hooks",
		Where:  "~/.codex/hooks.json (hooks.PreToolUse; under $CODEX_HOME when set)",
		FailClosed: "no: Codex has no fail-closed option, and a hook that fails, times out or is missing " +
			"lets the command run",
		Note: "Codex skips a new or changed hook until you trust it: open Codex, run /hooks, and trust the edict hook. " +
			"Admins can enforce it for everyone with a managed hook in requirements.toml (see edict hook --help).",
		path: func(l Locations) (string, error) {
			if l.CodexHome != "" {
				return filepath.Join(l.CodexHome, "hooks.json"), nil
			}
			return filepath.Join(l.Home, ".codex", "hooks.json"), nil
		},
		detect:  func(l Locations) bool { return agents.Codex(l.paths()) },
		event:   "PreToolUse",
		grouped: true,
		// Shell commands and unified exec both match as Bash.
		entry: func(cmd string) any {
			return matcherGroup{Matcher: "^Bash$", Hooks: []any{codexHandler{Type: "command", Command: cmd, Timeout: hookTimeout}}}
		},
	},
	{
		ID:         "cursor",
		Name:       "Cursor",
		Source:     "https://cursor.com/docs/agent/hooks",
		Where:      "~/.cursor/hooks.json (hooks.beforeShellExecution)",
		FailClosed: "yes: failClosed blocks the shell command when the hook is missing, crashes, times out or prints nothing",
		Note:       "Restart Cursor to pick up the hook.",
		path: func(l Locations) (string, error) {
			return filepath.Join(l.Home, ".cursor", "hooks.json"), nil
		},
		detect:  func(l Locations) bool { return agents.Cursor(l.paths()) },
		event:   "beforeShellExecution",
		version: 1,
		entry: func(cmd string) any {
			return cursorHandler{Command: cmd, Timeout: hookTimeout, FailClosed: true}
		},
	},
	{
		ID:     "vscode",
		Name:   "VS Code",
		Source: "https://code.visualstudio.com/docs/copilot/customization/hooks",
		Where:  "<repository>/.github/hooks/edict.json (hooks.PreToolUse; VS Code hooks are in preview)",
		FailClosed: "partly: under the Copilot harness a missing or crashing hook denies the call but a timeout lets it run; " +
			"under VS Code's Local agent every hook failure lets the call run",
		Note: "Commit .github/hooks/edict.json to share it with the repository. VS Code's Local agent runs it while " +
			"chat.useHooks is on (the default).",
		path: func(l Locations) (string, error) {
			if l.Workspace == "" {
				return "", errNoWorkspace
			}
			return filepath.Join(l.Workspace, ".github", "hooks", "edict.json"), nil
		},
		detect:         func(l Locations) bool { return agents.VSCode(l.paths()) },
		event:          "PreToolUse",
		version:        1,
		owned:          true,
		RepositoryFile: true,
		entry: func(cmd string) any {
			return vscodeHandler{Type: "command", Command: cmd, TimeoutSec: hookTimeout}
		},
	},
}

var errNoWorkspace = errors.New("VS Code hooks live in a repository: run this inside one, or pass --workspace")

// paths are the locations agent detection reads.
func (l Locations) paths() agents.Paths {
	return agents.Paths{Home: l.Home, ConfigDir: l.ConfigDir, ClaudeConfigDir: l.ClaudeConfigDir, CodexHome: l.CodexHome}
}

// ClientIDs lists the --client names.
func ClientIDs() []string {
	ids := make([]string, 0, len(Clients))
	for _, c := range Clients {
		ids = append(ids, c.ID)
	}
	return ids
}

// ClientByID returns the client with that --client name.
func ClientByID(id string) (Client, bool) {
	for _, c := range Clients {
		if c.ID == id {
			return c, true
		}
	}
	return Client{}, false
}

// Detect returns the clients that look installed, in order. A client
// whose hook is a file in the repository is left out when there is no
// repository, and a note says how to add it.
func Detect(l Locations) (found []Client, notes []string) {
	for _, c := range Clients {
		if !c.detect(l) {
			continue
		}
		if c.RepositoryFile && l.Workspace == "" {
			notes = append(notes, fmt.Sprintf("%s: skipped; its hook lives in a repository. Run this inside one, or use --client %s --workspace DIR.", c.Name, c.ID))
			continue
		}
		found = append(found, c)
	}
	return found, notes
}

// Path is the config file the client's hook is written to.
func (c Client) Path(l Locations) (string, error) { return c.path(l) }

// FindWorkspace returns the root of the git repository holding dir: the
// nearest directory, from dir up, with a .git entry (a directory, or a
// file in a worktree or submodule). It returns "" when there is none.
func FindWorkspace(dir string) string {
	for {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}
