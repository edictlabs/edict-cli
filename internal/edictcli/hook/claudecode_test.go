package hook

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func bashEvent(t *testing.T, command string) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{
		"session_id":      "s-1",
		"transcript_path": "/tmp/t.jsonl",
		"cwd":             "/work",
		"permission_mode": "default",
		"hook_event_name": "PreToolUse",
		"tool_name":       "Bash",
		"tool_input":      map[string]any{"command": command, "description": "run it"},
		"tool_use_id":     "toolu_1",
	})
	if err != nil {
		t.Fatalf("marshal event: %v", err)
	}
	return string(b)
}

func run(t *testing.T, stdin string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := RunClaudeCode(strings.NewReader(stdin), &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestRunClaudeCodeDenyShape(t *testing.T) {
	code, out, errOut := run(t, bashEvent(t, "cd infra && terraform apply -auto-approve"))
	if code != 0 {
		t.Fatalf("exit = %d, want 0", code)
	}
	if errOut != "" {
		t.Fatalf("stderr = %q, want empty", errOut)
	}
	if !strings.HasSuffix(out, "\n") || strings.Count(out, "\n") != 1 {
		t.Fatalf("stdout should be one JSON line, got %q", out)
	}
	// Exactly one top-level key with exactly the three documented fields.
	var raw map[string]map[string]string
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		t.Fatalf("stdout is not the decision JSON: %v (%q)", err, out)
	}
	if len(raw) != 1 {
		t.Fatalf("top-level keys = %v, want only hookSpecificOutput", raw)
	}
	d, ok := raw["hookSpecificOutput"]
	if !ok || len(d) != 3 {
		t.Fatalf("hookSpecificOutput = %v, want exactly 3 fields", d)
	}
	if d["hookEventName"] != "PreToolUse" {
		t.Errorf("hookEventName = %q", d["hookEventName"])
	}
	if d["permissionDecision"] != "deny" {
		t.Errorf("permissionDecision = %q", d["permissionDecision"])
	}
	reason := d["permissionDecisionReason"]
	for _, want := range []string{"terraform apply -auto-approve", "request_change", "status", "passkey", "envelope_id", "read-only"} {
		if !strings.Contains(reason, want) {
			t.Errorf("reason lacks %q: %s", want, reason)
		}
	}
	if strings.Contains(reason, "—") {
		t.Errorf("reason contains an em dash: %s", reason)
	}
}

func TestRunClaudeCodeNoDecision(t *testing.T) {
	cases := []struct {
		name       string
		stdin      string
		wantStderr bool
	}{
		{"harmless bash", bashEvent(t, "grep -rn aws internal/"), false},
		{"local-only form", bashEvent(t, "terraform fmt -recursive"), false},
		{"empty command", bashEvent(t, ""), false},
		{"non-Bash tool", `{"hook_event_name":"PreToolUse","tool_name":"Read","tool_input":{"file_path":"/work/aws.go"}}`, false},
		{"Write mentioning terraform", `{"hook_event_name":"PreToolUse","tool_name":"Write","tool_input":{"file_path":"x.sh","content":"terraform apply"}}`, false},
		{"MCP tool", `{"hook_event_name":"PreToolUse","tool_name":"mcp__edict__request_change","tool_input":{}}`, false},
		{"other event", `{"hook_event_name":"PostToolUse","tool_name":"Bash","tool_input":{"command":"aws s3 rm s3://b"}}`, false},
		{"malformed JSON", `{"tool_name":"Bash",`, true},
		{"not JSON", "aws s3 rm s3://b", true},
		{"empty input", "", true},
		{"JSON array", `[1,2]`, true},
		{"Bash without tool_input", `{"hook_event_name":"PreToolUse","tool_name":"Bash"}`, true},
		{"Bash tool_input wrong type", `{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":"aws s3 ls"}`, true},
		{"command wrong type", `{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":42}}`, true},
		{"tool_input null", `{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":null}`, true},
		{"command missing", `{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"description":"x"}}`, true},
		{"command null", `{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":null}}`, true},
		{"oversized", `{"tool_name":"Bash","tool_input":{"command":"` + strings.Repeat("a", MaxInputBytes) + `"}}`, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, out, errOut := run(t, tc.stdin)
			if code != 0 {
				t.Fatalf("exit = %d, want 0", code)
			}
			if out != "" {
				t.Fatalf("stdout = %q, want empty (no decision)", out)
			}
			if tc.wantStderr != (errOut != "") {
				t.Fatalf("stderr = %q, want note: %v", errOut, tc.wantStderr)
			}
			if tc.wantStderr && !strings.HasPrefix(errOut, "edict hook: ") {
				t.Fatalf("stderr note = %q, want edict hook: prefix", errOut)
			}
		})
	}
}

func TestRunClaudeCodeEventNameOptional(t *testing.T) {
	code, out, _ := run(t, `{"tool_name":"Bash","tool_input":{"command":"kubectl delete ns prod"}}`)
	if code != 0 || !strings.Contains(out, `"permissionDecision":"deny"`) {
		t.Fatalf("exit %d stdout %q, want deny", code, out)
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("closed") }

func TestRunClaudeCodeStdoutFailureBlocksViaExit2(t *testing.T) {
	var errOut bytes.Buffer
	code := RunClaudeCode(strings.NewReader(bashEvent(t, "aws s3 rm s3://b")), failingWriter{}, &errOut)
	if code != ExitBlock {
		t.Fatalf("exit = %d, want %d", code, ExitBlock)
	}
	if !strings.Contains(errOut.String(), "request_change") {
		t.Fatalf("stderr = %q, want the reason", errOut.String())
	}
}

func TestRunClaudeCodeBothChannelsFailStillBlocks(t *testing.T) {
	code := RunClaudeCode(strings.NewReader(bashEvent(t, "tofu apply")), failingWriter{}, failingWriter{})
	if code != ExitBlock {
		t.Fatalf("exit = %d, want %d", code, ExitBlock)
	}
}

func TestRunClaudeCodeUnwritableNoteIsHookError(t *testing.T) {
	var out bytes.Buffer
	code := RunClaudeCode(strings.NewReader("{not json"), &out, failingWriter{})
	if code != ExitError {
		t.Fatalf("exit = %d, want %d", code, ExitError)
	}
	if out.Len() != 0 {
		t.Fatalf("stdout = %q, want empty", out.String())
	}
}

func TestReasonTruncatesLongCommands(t *testing.T) {
	long := "aws s3 cp " + strings.Repeat("x", 1000)
	r := Reason(&Finding{Tool: "aws", Command: long})
	if strings.Contains(r, long) {
		t.Fatal("reason quotes the whole long command")
	}
	if !strings.Contains(r, long[:maxQuotedCommand]+"...") {
		t.Fatal("reason does not quote the truncated command")
	}
}
