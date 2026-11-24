package hook

import (
	"encoding/json"
	"fmt"
	"io"
)

// Cursor's beforeShellExecution hook (https://cursor.com/docs/agent/hooks):
//
//   - Input: the common fields (hook_event_name, conversation_id, ...)
//     plus command (the full terminal command), cwd and sandbox.
//   - Output: {"permission": "allow" | "deny" | "ask", "user_message",
//     "agent_message"}; user_message is shown in the client and
//     agent_message is sent to the agent. Exit 2 is the same as deny.
//   - Failure: invalid JSON or a response that does not match the schema
//     blocks a permission hook whatever failClosed says. With
//     "failClosed": true, which the installer sets, a crash, timeout,
//     non-zero exit or no output blocks the command too. So this adapter
//     answers every event with a valid response.
//
// "allow" is the only documented response that neither blocks nor
// prompts, so it is how this adapter says "no decision". Cursor does not
// treat it as an approval: Cursor staff confirm that a hook's allow does not
// override Cursor's own approval or allowlist, and that hooks can only
// deny (https://forum.cursor.com/t/hooks-return-allow-but-mcp-tool-still-requires-manual-approval-gets-skipped/155434/4,
// https://forum.cursor.com/t/beforeshellexecution-hook-permissions-allow-ask-ignored-allow-list-takes-precedence/144244),
// and when several hooks answer, any deny wins over ask and ask over
// allow, so another hook's deny still stands. "ask" is no alternative:
// staff confirm it is not enforced on any shell path
// (https://forum.cursor.com/t/beforeshellexecution-returns-permission-ask-but-sandboxed-agent-shell-still-runs-the-command-sandbox-true/155438).

// cursorEvent is the part of a Cursor hook event the adapter reads.
type cursorEvent struct {
	HookEventName string `json:"hook_event_name"`
	// Command is a pointer so a missing or null command is told apart
	// from an empty one.
	Command *string `json:"command"`
}

// cursorResponse is the documented permission response. Messages are
// omitted when empty.
type cursorResponse struct {
	Permission   string `json:"permission"`
	UserMessage  string `json:"user_message,omitempty"`
	AgentMessage string `json:"agent_message,omitempty"`
}

// cursorEventName is the event the installer registers.
const cursorEventName = "beforeShellExecution"

// RunCursor handles one Cursor beforeShellExecution event from stdin. A
// steered command gets a deny response whose agent_message tells the
// agent to use Edict. Every other event, including input the adapter
// cannot read (with a note on stderr), gets {"permission": "allow"},
// which leaves Cursor's own approval in charge.
//
// Fail closed holds when the hook is installed with failClosed: a missing
// edict, a crash, a timeout or a failed write blocks the command.
func RunCursor(stdin io.Reader, stdout, stderr io.Writer) int {
	data, note := readEvent(stdin)
	if note != "" {
		return cursorNoDecision(stdout, stderr, note)
	}
	var ev cursorEvent
	if err := json.Unmarshal(data, &ev); err != nil {
		return cursorNoDecision(stdout, stderr, fmt.Sprintf("hook input is not a JSON object (%v); not checked", err))
	}
	if ev.HookEventName != "" && ev.HookEventName != cursorEventName {
		return cursorRespond(stdout, cursorResponse{Permission: "allow"})
	}
	if ev.Command == nil {
		return cursorNoDecision(stdout, stderr, cursorEventName+" event has no command; not checked")
	}
	f := Inspect(*ev.Command)
	if f == nil {
		return cursorRespond(stdout, cursorResponse{Permission: "allow"})
	}
	reason := Reason(f)
	code := cursorRespond(stdout, cursorResponse{
		Permission:   "deny",
		UserMessage:  fmt.Sprintf("Edict steered `%s` (%s) to Edict: the agent was told to request the change through Edict instead.", quoted(f.Command), f.Tool),
		AgentMessage: reason,
	})
	if code != ExitOK {
		// Cursor documents exit 2 as deny, so a deny that could not be
		// written still blocks.
		return denyExit2(stderr, reason)
	}
	return ExitOK
}

// cursorNoDecision notes on stderr why the event was not checked and
// answers allow. If either write fails the hook exits 1, which blocks
// under failClosed.
func cursorNoDecision(stdout, stderr io.Writer, note string) int {
	if noDecision(stderr, note) != ExitOK {
		return ExitError
	}
	return cursorRespond(stdout, cursorResponse{Permission: "allow"})
}

// cursorRespond writes one response line. A failed write exits 1.
func cursorRespond(stdout io.Writer, r cursorResponse) int {
	out, err := json.Marshal(r)
	if err != nil {
		return ExitError
	}
	if _, err := stdout.Write(append(out, '\n')); err != nil {
		return ExitError
	}
	return ExitOK
}
