package hook

import "io"

// VS Code agent hooks are in preview and run under two harnesses that
// read the same .github/hooks/*.json files but differ in what they send
// and how they fail (https://code.visualstudio.com/docs/copilot/customization/hooks):
//
//   - The Local harness (VS Code's own agent) sends snake_case PreToolUse
//     events. Its terminal tool is run_in_terminal with the command at
//     tool_input.command (microsoft/vscode at d563e1b9,
//     src/vs/workbench/contrib/chat/common/tools/terminalToolIds.ts and
//     src/vs/workbench/contrib/terminalContrib/chatAgentTools/browser/tools/runInTerminalTool.ts).
//     It ignores matchers, so the hook sees every tool call. Exit 2
//     denies with stderr as the reason; a failure to start, a timeout or
//     any other exit code is a non-blocking warning and the tool runs
//     (extensions/copilot/src/platform/chat/node/hookExecutor.ts and
//     https://code.visualstudio.com/docs/agents/reference/hooks-reference).
//   - The Copilot harness reads the PascalCase "PreToolUse" alias with
//     snake_case fields and Claude tool names, so the shell tool is
//     "Bash" (https://docs.github.com/en/copilot/reference/hooks-reference).
//     Exit 2 denies; any other non-zero exit, a crash included, denies
//     ("Denied by preToolUse hook (hook errored)"); a timeout or invalid
//     output falls through to the normal permission flow.
//
// The two harnesses read deny decisions from different JSON fields, so
// the adapter denies the way both document identically: exit 2 with the
// reason on stderr.

// vscodeShellTools are the terminal tool names of both harnesses.
var vscodeShellTools = []string{"run_in_terminal", "Bash"}

// RunVSCode handles one VS Code PreToolUse event from stdin. A steered
// terminal command exits 2 with the reason on stderr. Anything else exits
// 0 with nothing on stdout, which both harnesses read as no decision.
//
// Fail closed only partly holds: under the Copilot harness a missing or
// crashing edict denies the call, but a timeout lets it run; under the
// Local harness every failure lets the call run.
func RunVSCode(stdin io.Reader, stdout, stderr io.Writer) int {
	return runPreToolUse(stdin, stdout, stderr, denyVSCode, vscodeShellTools...)
}

func denyVSCode(_, stderr io.Writer, reason string) int {
	return denyExit2(stderr, reason)
}
