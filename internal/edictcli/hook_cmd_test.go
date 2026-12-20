package edictcli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/edictlabs/edict-cli/internal/edictcli/hooksetup"
)

// isolateHooks isolates the machine as isolate does, and also Codex's
// home and the working directory, so the VS Code workspace is a temp
// repository.
func isolateHooks(t *testing.T) (home, repo string) {
	t.Helper()
	home = isolate(t)
	t.Setenv("CODEX_HOME", "")
	repo = filepath.Join(home, "repo")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(repo)
	return home, repo
}

func TestHookInstallUninstallEveryClient(t *testing.T) {
	home, repo := isolateHooks(t)
	files := map[string]string{
		"claude-code": filepath.Join(home, ".claude", "settings.json"),
		"codex":       filepath.Join(home, ".codex", "hooks.json"),
		"cursor":      filepath.Join(home, ".cursor", "hooks.json"),
		"vscode":      filepath.Join(repo, ".github", "hooks", "edict.json"),
	}
	original := "{\n  \"theme\": \"dark\"\n}\n"
	for id, path := range files {
		t.Run(id, func(t *testing.T) {
			if id != "vscode" {
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			code, out, _ := runCLI([]string{"hook", "install", "--client", id, "--dry-run"}, "")
			if code != 0 || !strings.Contains(out, "would add the edict hook") || !strings.Contains(out, "Dry run: nothing was written.") {
				t.Fatalf("dry run: exit %d, stdout %q", code, out)
			}
			code, out, _ = runCLI([]string{"hook", "install", "--client", id}, "")
			if code != 0 || !strings.Contains(out, "added the edict hook") || !strings.Contains(out, "Fails closed:") ||
				!strings.Contains(out, "not a security boundary") {
				t.Fatalf("install: exit %d, stdout %q", code, out)
			}
			b, err := os.ReadFile(path)
			if err != nil || !strings.Contains(string(b), "edict hook --client "+id) {
				t.Fatalf("config = %q, %v", b, err)
			}
			code, out, _ = runCLI([]string{"hook", "install", "--client", id}, "")
			if code != 0 || !strings.Contains(out, "already has the edict hook") {
				t.Errorf("second install: exit %d, stdout %q", code, out)
			}
			code, out, _ = runCLI([]string{"hook", "uninstall", "--client", id}, "")
			if code != 0 || !strings.Contains(out, "removed the edict hook") {
				t.Fatalf("uninstall: exit %d, stdout %q", code, out)
			}
			if id == "vscode" {
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Errorf("edict.json left behind: %v", err)
				}
				return
			}
			if b, err := os.ReadFile(path); err != nil || string(b) != original {
				t.Errorf("after uninstall = %q, %v; want the original bytes", b, err)
			}
		})
	}
}

func TestHookInstallWorkspaceFlag(t *testing.T) {
	home, _ := isolateHooks(t)
	other := filepath.Join(home, "other")
	if err := os.MkdirAll(other, 0o700); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := runCLI([]string{"hook", "install", "--client", "vscode", "--workspace", other}, "")
	if code != 0 || errOut != "" && !strings.Contains(errOut, "PATH") {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if _, err := os.Stat(filepath.Join(other, ".github", "hooks", "edict.json")); err != nil {
		t.Fatal(err)
	}
	code, _, errOut = runCLI([]string{"hook", "install", "--client", "vscode", "--workspace", filepath.Join(home, "nope")}, "")
	if code != 1 || !strings.Contains(errOut, "--workspace") {
		t.Errorf("missing workspace: exit %d, stderr %q", code, errOut)
	}
}

func TestHookInstallOutsideRepositoryNeedsWorkspace(t *testing.T) {
	home := isolate(t)
	t.Chdir(home)
	code, out, _ := runCLI([]string{"hook", "install", "--client", "vscode"}, "")
	if code != 1 || !strings.Contains(out, "VS Code: failed") || !strings.Contains(out, "--workspace") {
		t.Errorf("exit %d, stdout %q", code, out)
	}
}

func TestHookUsage(t *testing.T) {
	isolateHooks(t)
	cases := []struct {
		args       []string
		stdin      string
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{[]string{"hook", "install"}, "", 1, "", "no supported agent client found"},
		{[]string{"hook", "install", "--client", "zed"}, "", 1, "", `unknown client "zed"`},
		{[]string{"hook", "uninstall", "--client", "cursor", "extra"}, "", 1, "", "unexpected argument"},
		{[]string{"hook", "install", "--help"}, "", 0, "requirements.toml", ""},
		{[]string{"hook", "install", "--bogus"}, "", 1, "", "flag provided but not defined"},
		{[]string{"hook", "--client", "zed"}, "{}", 1, "", `unknown client "zed"`},
		{[]string{"hook", "--client", "cursor"}, `{"hook_event_name":"beforeShellExecution","command":"aws s3 ls"}`, 0, `"permission":"deny"`, ""},
		{[]string{"hook", "--client", "cursor"}, `{"hook_event_name":"beforeShellExecution","command":"ls"}`, 0, `{"permission":"allow"}`, ""},
		{[]string{"hook", "--client", "codex"}, `{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"terraform apply"}}`, 0, `"permissionDecision":"deny"`, ""},
		{[]string{"hook", "--client", "vscode"}, `{"hook_event_name":"PreToolUse","tool_name":"run_in_terminal","tool_input":{"command":"helm upgrade x ./c"}}`, 2, "", "request_change"},
		{[]string{"hook", "--client", "claude-code"}, `{"tool_name":"Bash","tool_input":{"command":"aws s3 ls"}}`, 0, `"permissionDecision":"deny"`, ""},
	}
	for _, tc := range cases {
		code, out, errOut := runCLI(tc.args, tc.stdin)
		if code != tc.wantCode || !strings.Contains(out, tc.wantStdout) || !strings.Contains(errOut, tc.wantStderr) {
			t.Errorf("%v: exit %d, stdout %q, stderr %q", tc.args, code, out, errOut)
		}
	}
}

func TestHookHelpStatesFailClosedPerClient(t *testing.T) {
	_, out, _ := runCLI([]string{"hook", "--help"}, "")
	for _, want := range []string{
		"claude-code", "Fails closed: yes: onFailure",
		"codex", "Fails closed: no: Codex has no fail-closed option",
		"cursor", "Fails closed: yes: failClosed",
		"vscode", "Fails closed: partly",
		"allow_managed_hooks_only", "/etc/codex/requirements.toml",
		"not a security boundary",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("hook help lacks %q", want)
		}
	}
	if strings.Contains(out, "\u2014") {
		t.Error("hook help contains an em dash")
	}
	for i, line := range strings.Split(out, "\n") {
		if len(line) > 80 && !strings.HasPrefix(line, "Steered tools:") {
			t.Errorf("help line %d is %d columns: %q", i+1, len(line), line)
		}
	}
}

// TestEveryInstallableClientHasAnAdapter: install never writes a
// --client the hook cannot run.
func TestEveryInstallableClientHasAnAdapter(t *testing.T) {
	for _, id := range hooksetup.ClientIDs() {
		if _, ok := hookAdapters[id]; !ok {
			t.Errorf("client %s has no adapter", id)
		}
	}
	if len(hookAdapters) != len(hooksetup.Clients) {
		t.Errorf("%d adapters for %d clients", len(hookAdapters), len(hooksetup.Clients))
	}
}

func TestHookResultWriteFailureIsReported(t *testing.T) {
	isolateHooks(t)
	var errOut strings.Builder
	code := Run([]string{"hook", "install", "--client", "cursor", "--dry-run"}, strings.NewReader(""), failingWriter{}, &errOut)
	if code != 1 || !strings.Contains(errOut.String(), "could not write the result") {
		t.Fatalf("exit %d, stderr %q", code, errOut.String())
	}
}
