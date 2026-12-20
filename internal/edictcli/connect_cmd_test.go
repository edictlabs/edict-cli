package edictcli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHookInstallWithoutClientUsesDetected(t *testing.T) {
	home, _ := isolateHooks(t)
	for _, dir := range []string{".claude", ".cursor"} {
		if err := os.MkdirAll(filepath.Join(home, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	code, out, _ := runCLI([]string{"hook", "install"}, "")
	if code != 0 || !strings.Contains(out, "Claude Code: added the edict hook") || !strings.Contains(out, "Cursor: added the edict hook") ||
		strings.Contains(out, "Codex") {
		t.Fatalf("install: exit %d, stdout %q", code, out)
	}
	for _, p := range []string{filepath.Join(home, ".claude", "settings.json"), filepath.Join(home, ".cursor", "hooks.json")} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s not written: %v", p, err)
		}
	}
	code, out, _ = runCLI([]string{"hook", "uninstall"}, "")
	if code != 0 || !strings.Contains(out, "Claude Code: removed the edict hook") || !strings.Contains(out, "Cursor: removed the edict hook") {
		t.Fatalf("uninstall: exit %d, stdout %q", code, out)
	}
}

func TestHookInstallWithoutClientSkipsVSCodeOutsideRepository(t *testing.T) {
	home := isolate(t)
	t.Setenv("CODEX_HOME", "")
	t.Chdir(home)
	if err := os.MkdirAll(filepath.Join(home, ".config", "Code", "User"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, "Library", "Application Support", "Code", "User"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, "AppData", "Code", "User"), 0o700); err != nil {
		t.Fatal(err)
	}
	code, out, _ := runCLI([]string{"hook", "install"}, "")
	if code != 0 || !strings.Contains(out, "VS Code: skipped") {
		t.Fatalf("exit %d, stdout %q", code, out)
	}
}

func TestConnect(t *testing.T) {
	home, repo := isolateHooks(t)
	for _, dir := range []string{".claude", ".cursor"} {
		if err := os.MkdirAll(filepath.Join(home, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	code, out, _ := runCLI([]string{"connect", "--dry-run", "--no-login"}, "")
	if code != 0 || !strings.Contains(out, "Claude Code: would add the edict entry") || !strings.Contains(out, "Cursor: would add the edict hook") ||
		!strings.Contains(out, "Dry run: nothing was written.") {
		t.Fatalf("dry run: exit %d, stdout %q", code, out)
	}
	if _, err := os.Stat(filepath.Join(home, ".claude.json")); !os.IsNotExist(err) {
		t.Fatalf("dry run wrote ~/.claude.json: %v", err)
	}

	code, out, _ = runCLI([]string{"connect", "--no-login"}, "")
	if code != 0 {
		t.Fatalf("connect: exit %d, stdout %q", code, out)
	}
	for _, want := range []string{
		"Edict MCP server", "Claude Code: added the edict entry", "Cursor: added the edict entry",
		"Edict hook", "Claude Code: added the edict hook", "Cursor: added the edict hook",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("connect output lacks %q:\n%s", want, out)
		}
	}
	if b, err := os.ReadFile(filepath.Join(home, ".claude.json")); err != nil || !strings.Contains(string(b), "https://platform.edictlabs.ai/api/v1/mcp") {
		t.Errorf("~/.claude.json = %q, %v", b, err)
	}
	if b, err := os.ReadFile(filepath.Join(home, ".claude", "settings.json")); err != nil || !strings.Contains(string(b), "edict hook --client claude-code") {
		t.Errorf("settings.json = %q, %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(repo, ".github", "hooks", "edict.json")); !os.IsNotExist(err) {
		t.Error("connect wrote a VS Code hook although VS Code is not installed")
	}

	code, out, _ = runCLI([]string{"connect", "--no-login"}, "")
	if code != 0 || !strings.Contains(out, "already has the edict entry") || !strings.Contains(out, "already has the edict hook") {
		t.Errorf("second connect: exit %d, stdout %q", code, out)
	}
}

func TestConnectNamedClients(t *testing.T) {
	home, _ := isolateHooks(t)
	code, out, _ := runCLI([]string{"connect", "--no-login", "--client", "claude-desktop"}, "")
	if code != 0 || !strings.Contains(out, "Claude Desktop: set up by hand") || strings.Contains(out, "Edict hook") {
		t.Fatalf("claude-desktop: exit %d, stdout %q", code, out)
	}
	code, out, _ = runCLI([]string{"connect", "--no-login", "--client", "cursor", "--url", "http://localhost:8080"}, "")
	if code != 0 || !strings.Contains(out, "Cursor: added the edict entry") || !strings.Contains(out, "Cursor: added the edict hook") {
		t.Fatalf("cursor: exit %d, stdout %q", code, out)
	}
	if b, err := os.ReadFile(filepath.Join(home, ".cursor", "mcp.json")); err != nil || !strings.Contains(string(b), "http://localhost:8080/api/v1/mcp") {
		t.Errorf("mcp.json = %q, %v", b, err)
	}
}

func TestConnectUsage(t *testing.T) {
	isolateHooks(t)
	cases := []struct {
		args       []string
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{[]string{"connect"}, 1, "", "no supported agent found"},
		{[]string{"connect", "--client", "zed"}, 1, "", `unknown agent "zed"`},
		{[]string{"connect", "extra"}, 1, "", "unexpected argument"},
		{[]string{"connect", "--url", "http://example.com", "--client", "cursor"}, 1, "", "must use https"},
		{[]string{"connect", "--help"}, 0, "codex, claude-desktop", ""},
	}
	for _, tc := range cases {
		code, out, errOut := runCLI(tc.args, "")
		if code != tc.wantCode || !strings.Contains(out, tc.wantStdout) || !strings.Contains(errOut, tc.wantStderr) {
			t.Errorf("%v: exit %d, stdout %q, stderr %q", tc.args, code, out, errOut)
		}
	}
}
