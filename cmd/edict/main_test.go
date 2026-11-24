package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// buildEdict compiles the real binary with version metadata injected the
// way the Makefile does, so the end-to-end tests exercise ldflags, stdin,
// stdout, stderr and the process exit code together.
func buildEdict(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "edict")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	ldflags := "-X github.com/edictlabs/edict-cli/internal/edictcli.ReleaseVersion=9.9.9-e2e " +
		"-X github.com/edictlabs/edict-cli/internal/edictcli.CommitSHA=e2etest " +
		"-X github.com/edictlabs/edict-cli/internal/edictcli.BuildTime=2026-11-04T00:00:00Z"
	cmd := exec.Command("go", "build", "-ldflags", ldflags, "-o", bin, ".")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return bin
}

func runBinary(t *testing.T, bin, stdin string, args ...string) (int, string, string) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Stdin = strings.NewReader(stdin)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	code := 0
	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			t.Fatalf("run %s: %v", bin, err)
		}
		code = exitErr.ExitCode()
	}
	return code, out.String(), errOut.String()
}

func TestEdictBinaryEndToEnd(t *testing.T) {
	bin := buildEdict(t)

	t.Run("version carries ldflags", func(t *testing.T) {
		code, out, _ := runBinary(t, bin, "", "--version")
		if code != 0 || out != "edict 9.9.9-e2e (commit e2etest, built 2026-11-04T00:00:00Z)\n" {
			t.Fatalf("exit %d stdout %q", code, out)
		}
	})

	t.Run("deny", func(t *testing.T) {
		ev := `{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"bash -c \"npx cdk deploy --all\""}}`
		code, out, errOut := runBinary(t, bin, ev, "hook")
		if code != 0 || errOut != "" {
			t.Fatalf("exit %d stderr %q", code, errOut)
		}
		var got struct {
			HookSpecificOutput struct {
				HookEventName            string `json:"hookEventName"`
				PermissionDecision       string `json:"permissionDecision"`
				PermissionDecisionReason string `json:"permissionDecisionReason"`
			} `json:"hookSpecificOutput"`
		}
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatalf("stdout %q: %v", out, err)
		}
		h := got.HookSpecificOutput
		if h.HookEventName != "PreToolUse" || h.PermissionDecision != "deny" || !strings.Contains(h.PermissionDecisionReason, "request_change") {
			t.Fatalf("decision = %+v", h)
		}
	})

	t.Run("allow", func(t *testing.T) {
		ev := `{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"grep -rn terraform docs/"}}`
		code, out, errOut := runBinary(t, bin, ev, "hook")
		if code != 0 || out != "" || errOut != "" {
			t.Fatalf("exit %d stdout %q stderr %q", code, out, errOut)
		}
	})

	t.Run("malformed input fails open", func(t *testing.T) {
		code, out, errOut := runBinary(t, bin, "{not json", "hook")
		if code != 0 || out != "" || !strings.HasPrefix(errOut, "edict hook: ") {
			t.Fatalf("exit %d stdout %q stderr %q", code, out, errOut)
		}
	})

	t.Run("usage error never exits 2", func(t *testing.T) {
		code, _, _ := runBinary(t, bin, "", "hook", "--bogus")
		if code != 1 {
			t.Fatalf("exit %d, want 1", code)
		}
	})

	t.Run("cursor deny and allow", func(t *testing.T) {
		code, out, _ := runBinary(t, bin, `{"hook_event_name":"beforeShellExecution","command":"eksctl delete cluster x","cwd":"/w"}`, "hook", "--client", "cursor")
		var r struct {
			Permission   string `json:"permission"`
			AgentMessage string `json:"agent_message"`
		}
		if code != 0 || json.Unmarshal([]byte(out), &r) != nil || r.Permission != "deny" || !strings.Contains(r.AgentMessage, "request_change") {
			t.Fatalf("deny: exit %d stdout %q", code, out)
		}
		code, out, _ = runBinary(t, bin, `{"hook_event_name":"beforeShellExecution","command":"go test ./..."}`, "hook", "--client", "cursor")
		if code != 0 || strings.TrimSpace(out) != `{"permission":"allow"}` {
			t.Fatalf("allow: exit %d stdout %q", code, out)
		}
	})

	t.Run("codex deny", func(t *testing.T) {
		ev := `{"hook_event_name":"PreToolUse","turn_id":"t","tool_name":"Bash","tool_input":{"command":"az group delete -n rg"}}`
		code, out, _ := runBinary(t, bin, ev, "hook", "--client", "codex")
		if code != 0 || !strings.Contains(out, `"permissionDecision":"deny"`) {
			t.Fatalf("exit %d stdout %q", code, out)
		}
	})

	t.Run("vscode deny exits 2", func(t *testing.T) {
		ev := `{"hook_event_name":"PreToolUse","tool_name":"run_in_terminal","tool_input":{"command":"gcloud run deploy svc"}}`
		code, out, errOut := runBinary(t, bin, ev, "hook", "--client", "vscode")
		if code != 2 || out != "" || !strings.Contains(errOut, "request_change") {
			t.Fatalf("exit %d stdout %q stderr %q", code, out, errOut)
		}
	})
}
