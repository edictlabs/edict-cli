package hook

import (
	"fmt"
	"io"
)

// Exit codes. Claude Code, Codex and VS Code read exit 2 as "block the
// tool call", and Cursor reads it as deny, so the hook never uses 2 for
// its own errors: those exit 1, which each client treats as a hook
// failure (see the adapters for what each one does with a failure).
const (
	// ExitOK means the hook ran: a decision is on stdout, or stdout is
	// empty and there is no decision.
	ExitOK = 0
	// ExitError means a usage error, or that the hook could not write the
	// note or decision it owed.
	ExitError = 1
	// ExitBlock denies with the reason on stderr.
	ExitBlock = 2
)

// Reason is the message an agent reads when a command is steered. It says
// what to do instead, in words an agent can act on.
func Reason(f *Finding) string {
	return fmt.Sprintf("Edict steered this command away: `%s` runs %s on this machine. "+
		"Cloud and infrastructure work goes through Edict, not local tools, and this machine is meant to hold no cloud credentials, so read-only commands are steered too. "+
		"To change something, call the Edict MCP tool %s with the change you want (an action, a spec change, or a build). "+
		"Edict checks it against your org's rules, a person approves it with a passkey when it needs approval, "+
		"and Edict runs it with a credential scoped to that one call and returns a receipt. "+
		"If the result is pending, call %s with the envelope_id later. "+
		"If %s is not in your tools, or it errors, ask for the change with the edict CLI in the shell instead; it sends the same request: "+
		"run `edict request --json --env ENVIRONMENT \"the change in words\"` (or `edict request --json --file request.json` with the same request), "+
		"then `edict status ID --wait --json` for progress, and show the user the approval link it prints. Always pass --json. "+
		"If edict says it is not signed in, ask the user to run `edict login`. "+
		"To look something up, use Edict's read tools: %s and %s for an environment, %s for an account's inventory. "+
		"They show Edict's records, which can be out of date, not a live AWS call. "+
		"Never send a lookup through %s as a spec_change; that asks for a change. "+
		"If the read tools are not in your tools, or none has the answer, tell the user. Do not retry the command another way.",
		quoted(f.Command), f.Tool, MCPToolRequestChange, MCPToolStatus, MCPToolRequestChange,
		MCPToolListResources, MCPToolGetEnvironment, MCPToolListDiscoveredResources, MCPToolRequestChange)
}

// quoted bounds how much of the steered command a message quotes back, so
// a long script does not drown the instruction.
func quoted(cmd string) string {
	if r := []rune(cmd); len(r) > maxQuotedCommand {
		return string(r[:maxQuotedCommand]) + "..."
	}
	return cmd
}

// maxQuotedCommand bounds how much of the steered command the reason
// quotes back.
const maxQuotedCommand = 200

// RunClaudeCode handles one Claude Code PreToolUse event from stdin
// (https://code.claude.com/docs/en/hooks, PreToolUse input: tool_name
// "Bash", tool_input.command). A steered Bash command is denied with the
// documented hookSpecificOutput decision on stdout. Anything else exits 0
// with nothing on stdout, which in Claude Code means "no decision": the
// normal permission flow still applies, so the hook never approves
// anything.
//
// Input the hook cannot read (malformed JSON, oversized, an unexpected
// shape) also exits 0 with no decision and a short note on stderr. That is
// fail open, and it is deliberate: the hook steers, it does not enforce,
// and blocking every shell command because one event was odd would break
// the agent for no security gain. The installed hook still fails closed
// when the hook binary is missing, crashes or times out (onFailure:
// "block", Claude Code v2.1.295 or later), which is the failure that
// means the hook is not running at all.
func RunClaudeCode(stdin io.Reader, stdout, stderr io.Writer) int {
	return runPreToolUse(stdin, stdout, stderr, denyHookSpecific, "Bash")
}
