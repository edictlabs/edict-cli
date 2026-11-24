package hook

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "rewrite the golden files")

// adapter is one client's hook runner with sample events in its format.
type adapter struct {
	id  string
	run func(io.Reader, io.Writer, io.Writer) int
	// event builds a shell event for command in the client's format.
	event func(command string) string
	// other is an event the adapter must not decide on.
	other string
}

func snakeShellEvent(tool string) func(string) string {
	return func(command string) string {
		b, _ := json.Marshal(map[string]any{
			"session_id":      "s-1",
			"cwd":             "/work",
			"hook_event_name": "PreToolUse",
			"tool_name":       tool,
			"tool_input":      map[string]any{"command": command},
			"tool_use_id":     "t-1",
		})
		return string(b)
	}
}

var adapters = []adapter{
	{
		id:    "claude-code",
		run:   RunClaudeCode,
		event: snakeShellEvent("Bash"),
		other: `{"hook_event_name":"PreToolUse","tool_name":"Read","tool_input":{"file_path":"/work/aws.tf"}}`,
	},
	{
		// Codex documents the same event shape with extra fields such as
		// turn_id and model (https://learn.chatgpt.com/docs/hooks).
		id:  "codex",
		run: RunCodex,
		event: func(command string) string {
			b, _ := json.Marshal(map[string]any{
				"session_id":      "s-1",
				"turn_id":         "turn-1",
				"cwd":             "/work",
				"model":           "gpt-6",
				"permission_mode": "default",
				"hook_event_name": "PreToolUse",
				"tool_name":       "Bash",
				"tool_use_id":     "call-1",
				"tool_input":      map[string]any{"command": command},
			})
			return string(b)
		},
		other: `{"hook_event_name":"PreToolUse","tool_name":"apply_patch","tool_input":{"command":"*** Begin Patch\n*** Add File: deploy.sh\n+aws s3 rb s3://b\n*** End Patch"}}`,
	},
	{
		id:  "cursor",
		run: RunCursor,
		event: func(command string) string {
			b, _ := json.Marshal(map[string]any{
				"conversation_id": "c-1",
				"generation_id":   "g-1",
				"hook_event_name": "beforeShellExecution",
				"cursor_version":  "3.1.0",
				"workspace_roots": []string{"/work"},
				"command":         command,
				"cwd":             "/work",
				"sandbox":         false,
			})
			return string(b)
		},
		other: `{"hook_event_name":"beforeReadFile","file_path":"/work/main.tf","content":"terraform"}`,
	},
	{
		// VS Code's Local harness: run_in_terminal with its documented
		// input fields.
		id:  "vscode",
		run: RunVSCode,
		event: func(command string) string {
			b, _ := json.Marshal(map[string]any{
				"timestamp":       "2026-11-04T12:00:00.000Z",
				"cwd":             "/work",
				"session_id":      "s-1",
				"hook_event_name": "PreToolUse",
				"tool_name":       "run_in_terminal",
				"tool_input":      map[string]any{"command": command, "explanation": "deploy", "goal": "Deploy", "mode": "sync"},
				"tool_use_id":     "t-1",
			})
			return string(b)
		},
		other: `{"hook_event_name":"PreToolUse","tool_name":"create_file","tool_input":{"filePath":"/work/x.sh","content":"aws s3 ls"}}`,
	},
}

// adapterCases are the events every adapter's golden output covers.
func adapterCases(a adapter) map[string]string {
	return map[string]string{
		"deny-aws":        a.event("aws s3 rm s3://prod-bucket --recursive"),
		"deny-wrapped":    a.event(`cd infra && bash -c "terraform apply -auto-approve"`),
		"deny-read-only":  a.event("kubectl get pods -n prod"),
		"allow-harmless":  a.event("grep -rn aws internal/"),
		"allow-local":     a.event("terraform fmt -recursive"),
		"allow-empty":     a.event(""),
		"other-tool":      a.other,
		"malformed":       `{"command":`,
		"missing-command": strings.Replace(a.event("x"), `"command":"x"`, `"description":"x"`, 1),
	}
}

func runAdapter(a adapter, stdin string, stdout, stderr io.Writer) int {
	return a.run(strings.NewReader(stdin), stdout, stderr)
}

func checkGolden(t *testing.T, path string, got []byte) {
	t.Helper()
	if *update {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden (run go test -update): %v", err)
	}
	if string(got) != string(want) {
		t.Errorf("%s mismatch:\n--- got\n%s\n--- want\n%s", path, got, want)
	}
}

// TestAdaptersGolden: each adapter's exit code, stdout and stderr for
// each event match testdata/adapters/<client>/<case>.golden exactly, and
// the input is kept next to it as <case>.input.json.
func TestAdaptersGolden(t *testing.T) {
	for _, a := range adapters {
		for name, in := range adapterCases(a) {
			t.Run(a.id+"/"+name, func(t *testing.T) {
				var out, errOut bytes.Buffer
				code := runAdapter(a, in, &out, &errOut)
				got := fmt.Sprintf("exit %d\n--- stdout\n%s--- stderr\n%s", code, out.String(), errOut.String())
				dir := filepath.Join("testdata", "adapters", a.id)
				checkGolden(t, filepath.Join(dir, name+".input.json"), []byte(in+"\n"))
				checkGolden(t, filepath.Join(dir, name+".golden"), []byte(got))
			})
		}
	}
}

// decision is what a client does with an adapter's answer, read the way
// that client documents it.
type decision int

const (
	noDecisionMade decision = iota
	denied
	blockedAsFailure
)

// clientReads interprets an adapter's exit code and stdout as the client
// would, from each client's documented contract.
func clientReads(t *testing.T, id string, code int, stdout string) decision {
	t.Helper()
	switch id {
	case "claude-code", "codex":
		switch code {
		case ExitBlock:
			return denied
		case ExitOK:
			if stdout == "" {
				return noDecisionMade
			}
			var d hookSpecificDeny
			if err := json.Unmarshal([]byte(stdout), &d); err != nil || d.HookSpecificOutput.PermissionDecision != "deny" ||
				d.HookSpecificOutput.HookEventName != "PreToolUse" || d.HookSpecificOutput.PermissionDecisionReason == "" {
				t.Fatalf("%s: stdout is not a documented decision: %q", id, stdout)
			}
			return denied
		default:
			return blockedAsFailure
		}
	case "cursor":
		switch code {
		case ExitBlock:
			return denied
		case ExitOK:
			var r map[string]string
			if err := json.Unmarshal([]byte(stdout), &r); err != nil {
				t.Fatalf("cursor: invalid JSON blocks the command: %q", stdout)
			}
			for k := range r {
				if k != "permission" && k != "user_message" && k != "agent_message" {
					t.Fatalf("cursor: undocumented field %q", k)
				}
			}
			switch r["permission"] {
			case "deny":
				if r["agent_message"] == "" || r["user_message"] == "" {
					t.Fatalf("cursor: deny without messages: %q", stdout)
				}
				return denied
			case "allow":
				return noDecisionMade
			}
			t.Fatalf("cursor: permission %q", r["permission"])
		default:
			return blockedAsFailure
		}
	case "vscode":
		switch code {
		case ExitBlock:
			return denied
		case ExitOK:
			if stdout != "" {
				t.Fatalf("vscode: no decision must print nothing, got %q", stdout)
			}
			return noDecisionMade
		default:
			return blockedAsFailure
		}
	}
	t.Fatalf("unknown client %s", id)
	return noDecisionMade
}

// TestAdaptersShareTheSteeringDecision: for the same command every
// adapter reaches the same decision Inspect makes, read through each
// client's own contract.
func TestAdaptersShareTheSteeringDecision(t *testing.T) {
	commands := []string{
		"aws s3 ls", "terraform apply", "env AWS_PROFILE=prod aws sts get-caller-identity", "sudo kubectl delete ns x",
		"echo aws", "terraform validate", "helm template ./chart", "ls -la", "git commit -m 'bump terraform'",
		"npx cdk deploy", "pulumi up --yes", "gcloud compute instances list", "bash -lc 'tofu apply'",
	}
	for _, a := range adapters {
		for _, cmd := range commands {
			var out, errOut bytes.Buffer
			code := runAdapter(a, a.event(cmd), &out, &errOut)
			got := clientReads(t, a.id, code, out.String())
			want := noDecisionMade
			if Inspect(cmd) != nil {
				want = denied
			}
			if got != want {
				t.Errorf("%s %q: decision %d, want %d (exit %d, stdout %q, stderr %q)", a.id, cmd, got, want, code, out.String(), errOut.String())
			}
			if got == denied {
				msg := out.String() + errOut.String()
				if !strings.Contains(msg, "request_change") || !strings.Contains(msg, "Edict") {
					t.Errorf("%s %q: denial does not point to Edict: %s", a.id, cmd, msg)
				}
			}
		}
	}
}

// TestAdaptersFailClosedOnBrokenOutput: when the adapter cannot write
// its answer, the result is never a silent pass for a steered command:
// it denies (exit 2) or fails (exit 1), which Claude Code and Cursor
// block as installed. For a command that is not steered, a failed write
// is a hook failure (exit 1) for Cursor, which blocks under failClosed.
func TestAdaptersFailClosedOnBrokenOutput(t *testing.T) {
	for _, a := range adapters {
		code := runAdapter(a, a.event("aws s3 rb s3://b"), failingWriter{}, failingWriter{})
		if code != ExitBlock {
			t.Errorf("%s: steered command with broken stdout and stderr exits %d, want %d", a.id, code, ExitBlock)
		}
		var errOut bytes.Buffer
		code = runAdapter(a, a.event("aws s3 rb s3://b"), failingWriter{}, &errOut)
		if code != ExitBlock || !strings.Contains(errOut.String(), "request_change") {
			t.Errorf("%s: broken stdout exits %d with stderr %q, want deny with reason", a.id, code, errOut.String())
		}
	}
	code := RunCursor(strings.NewReader(adapters[2].event("ls")), failingWriter{}, io.Discard)
	if code != ExitError {
		t.Errorf("cursor: unwritable allow exits %d, want %d (a failure, blocked by failClosed)", code, ExitError)
	}
	code = RunCursor(strings.NewReader("{not json"), io.Discard, failingWriter{})
	if code != ExitError {
		t.Errorf("cursor: unwritable note exits %d, want %d", code, ExitError)
	}
}

// TestCursorAlwaysAnswers: with failClosed, no output blocks the command,
// so the Cursor adapter answers every event, unreadable ones included.
func TestCursorAlwaysAnswers(t *testing.T) {
	for _, in := range []string{"", "{", "[]", `{"hook_event_name":"beforeShellExecution"}`, `{"command":null}`, `{"command":42}`, strings.Repeat("x", MaxInputBytes+1)} {
		var out, errOut bytes.Buffer
		code := RunCursor(strings.NewReader(in), &out, &errOut)
		if code != ExitOK || strings.TrimSpace(out.String()) != `{"permission":"allow"}` || errOut.Len() == 0 {
			t.Errorf("input %.40q: exit %d, stdout %q, stderr %q", in, code, out.String(), errOut.String())
		}
	}
}

// TestVSCodeCopilotHarnessEvent: the Copilot harness's PascalCase alias
// reports the shell tool as Bash.
func TestVSCodeCopilotHarnessEvent(t *testing.T) {
	ev := `{"hook_event_name":"PreToolUse","session_id":"s","timestamp":"2026-11-04T12:00:00Z","cwd":"/w","tool_name":"Bash","tool_input":{"command":"terraform destroy"}}`
	var out, errOut bytes.Buffer
	if code := RunVSCode(strings.NewReader(ev), &out, &errOut); code != ExitBlock || out.Len() != 0 || !strings.Contains(errOut.String(), "terraform destroy") {
		t.Errorf("exit %d, stdout %q, stderr %q", code, out.String(), errOut.String())
	}
}
