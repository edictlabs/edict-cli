package hook

import "io"

// RunCodex handles one Codex PreToolUse event from stdin.
//
// Codex documents the same snake_case event and decision shapes as Claude
// Code (https://learn.chatgpt.com/docs/hooks, formerly
// developers.openai.com/codex/hooks, section PreToolUse): shell commands,
// including unified exec (exec_command), arrive with tool_name "Bash" and
// the command at tool_input.command, and a call is denied with
// hookSpecificOutput.permissionDecision "deny" and a
// permissionDecisionReason, or with exit 2 and the reason on stderr.
// Anything that is not a steered shell command gets no decision (exit 0,
// nothing on stdout), and Codex's own approval flow applies.
//
// Codex has no fail-closed setting. Its docs say a PreToolUse "callback
// error, timeout, or malformed response can fail the hook without
// blocking the tool", and that unsupported output fields mark the hook
// failed and let the call continue. So when edict is missing, crashes or
// times out, the command runs unsteered. Codex also skips a new or
// changed hook until the developer trusts it in /hooks. Admins who need
// the hook to run for everyone can deploy it as a managed hook in
// requirements.toml (see "edict hook --help"); that makes it run and
// stops users disabling it, but it still does not fail closed.
func RunCodex(stdin io.Reader, stdout, stderr io.Writer) int {
	return runPreToolUse(stdin, stdout, stderr, denyHookSpecific, "Bash")
}
