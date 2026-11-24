package hook

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
)

// Every client adapter reads one hook event as JSON on stdin, finds the
// shell command in it, hands it to Inspect, and writes the steering
// decision back in that client's format. The functions here are the
// parts the adapters share; the decision itself is Inspect's alone.

// MaxInputBytes bounds the hook event read from stdin. Events for a shell
// call are a few kilobytes; anything larger is not inspected.
const MaxInputBytes = 1 << 20

// readEvent reads one hook event from stdin. A non-empty note means the
// input could not be read and is not checked.
func readEvent(stdin io.Reader) ([]byte, string) {
	data, err := io.ReadAll(io.LimitReader(stdin, MaxInputBytes+1))
	if err != nil {
		return nil, fmt.Sprintf("could not read hook input: %v; not checked", err)
	}
	if len(data) > MaxInputBytes {
		return nil, fmt.Sprintf("hook input is larger than %d bytes; not checked", MaxInputBytes)
	}
	return data, ""
}

// toolEvent is the part of a snake_case PreToolUse event the adapters
// read. Claude Code, Codex and VS Code all send this shape.
type toolEvent struct {
	HookEventName string          `json:"hook_event_name"`
	ToolName      string          `json:"tool_name"`
	ToolInput     json.RawMessage `json:"tool_input"`
}

type commandToolInput struct {
	// Command is a pointer so a missing or null command is told apart
	// from an empty one.
	Command *string `json:"command"`
}

// shellCall is what an adapter found in a PreToolUse event.
type shellCall struct {
	// Command is the shell command line, valid when IsShell.
	Command string
	// IsShell reports whether the event is a shell call to check.
	IsShell bool
	// Note, when set, says why the event could not be read; it is not
	// checked.
	Note string
}

// preToolUseShell finds the shell command in a PreToolUse event whose
// tool is one of shellTools, with the command at tool_input.command. Any
// other event or tool is not a shell call. The event name is optional, as
// older clients omit it.
func preToolUseShell(data []byte, shellTools ...string) shellCall {
	var ev toolEvent
	if err := json.Unmarshal(data, &ev); err != nil {
		return shellCall{Note: fmt.Sprintf("hook input is not a JSON object (%v); not checked", err)}
	}
	if ev.HookEventName != "" && ev.HookEventName != "PreToolUse" {
		return shellCall{}
	}
	if !slices.Contains(shellTools, ev.ToolName) {
		return shellCall{}
	}
	if len(ev.ToolInput) == 0 {
		return shellCall{Note: fmt.Sprintf("%s event has no tool_input; not checked", ev.ToolName)}
	}
	var in commandToolInput
	if err := json.Unmarshal(ev.ToolInput, &in); err != nil {
		return shellCall{Note: fmt.Sprintf("%s tool_input is not an object with a command (%v); not checked", ev.ToolName, err)}
	}
	if in.Command == nil {
		return shellCall{Note: fmt.Sprintf("%s tool_input has no command; not checked", ev.ToolName)}
	}
	return shellCall{Command: *in.Command, IsShell: true}
}

// noDecision writes a short note on stderr and returns no decision. If the
// note cannot be written the hook reports itself as failed (exit 1), so a
// broken environment is visible rather than silently skipped.
func noDecision(stderr io.Writer, note string) int {
	if _, err := fmt.Fprintf(stderr, "edict hook: %s\n", note); err != nil {
		return ExitError
	}
	return ExitOK
}

// hookSpecificDeny is the PreToolUse deny object Claude Code and Codex
// document.
type hookSpecificDeny struct {
	HookSpecificOutput hookSpecificDecision `json:"hookSpecificOutput"`
}

type hookSpecificDecision struct {
	HookEventName            string `json:"hookEventName"`
	PermissionDecision       string `json:"permissionDecision"`
	PermissionDecisionReason string `json:"permissionDecisionReason"`
}

// denyHookSpecific writes the hookSpecificOutput deny decision. If stdout
// cannot take it, it falls back to the other block both clients document:
// exit 2 with the reason on stderr.
func denyHookSpecific(stdout, stderr io.Writer, reason string) int {
	out, err := json.Marshal(hookSpecificDeny{HookSpecificOutput: hookSpecificDecision{
		HookEventName:            "PreToolUse",
		PermissionDecision:       "deny",
		PermissionDecisionReason: reason,
	}})
	if err == nil {
		_, err = stdout.Write(append(out, '\n'))
	}
	if err == nil {
		return ExitOK
	}
	return denyExit2(stderr, reason)
}

// denyExit2 blocks with exit 2 and the reason on stderr.
func denyExit2(stderr io.Writer, reason string) int {
	// The stderr write error is ignored on purpose. Exit 2
	// blocks the call even if stderr cannot take the reason either; the
	// agent then sees the client's generic block message, and no channel
	// is left to report the failure on.
	_, _ = io.WriteString(stderr, reason+"\n")
	return ExitBlock
}

// runPreToolUse is the flow the snake_case PreToolUse adapters share:
// read, find the shell command, inspect it, and deny through deny when it
// is steered. Anything else is no decision.
func runPreToolUse(stdin io.Reader, stdout, stderr io.Writer, deny func(stdout, stderr io.Writer, reason string) int, shellTools ...string) int {
	data, note := readEvent(stdin)
	if note != "" {
		return noDecision(stderr, note)
	}
	call := preToolUseShell(data, shellTools...)
	if call.Note != "" {
		return noDecision(stderr, call.Note)
	}
	if !call.IsShell {
		return ExitOK
	}
	f := Inspect(call.Command)
	if f == nil {
		return ExitOK
	}
	return deny(stdout, stderr, Reason(f))
}
