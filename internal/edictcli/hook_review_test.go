package edictcli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// vscodeInstalled makes VS Code look installed on every platform's user
// config directory.
func vscodeInstalled(t *testing.T, home string) {
	t.Helper()
	for _, dir := range []string{
		filepath.Join(home, ".config", "Code", "User"),
		filepath.Join(home, "Library", "Application Support", "Code", "User"),
		filepath.Join(home, "AppData", "Code", "User"),
	} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDetectedVSCodeHookNeedsAYes(t *testing.T) {
	home, repo := isolateHooks(t)
	vscodeInstalled(t, home)
	file := filepath.Join(repo, ".github", "hooks", "edict.json")

	code, out, _ := runCLI([]string{"hook", "install"}, "")
	if code != 0 || !strings.Contains(out, "VS Code: skipped; its hook is a file in the repository") {
		t.Fatalf("no terminal: exit %d, %q", code, out)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatal("a repository file was written without a yes")
	}

	testTerminal = true
	t.Cleanup(func() { testTerminal = false })
	if code, out, _ = runCLI([]string{"hook", "install"}, "n\n"); code != 0 || !strings.Contains(out, "VS Code: skipped. Use --client vscode to write it.") {
		t.Fatalf("declined: exit %d, %q", code, out)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatal("written after a no")
	}
	if code, out, _ = runCLI([]string{"hook", "install"}, "y\n"); code != 0 || !strings.Contains(out, "VS Code: added the edict hook") {
		t.Fatalf("accepted: exit %d, %q", code, out)
	}
	if _, err := os.Stat(file); err != nil {
		t.Fatalf("not written after a yes: %v", err)
	}
}

func TestHookInstallReportsEachClientAndFailsOnPartialFailure(t *testing.T) {
	home, _ := isolateHooks(t)
	for _, dir := range []string{".claude", ".cursor"} {
		if err := os.MkdirAll(filepath.Join(home, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// A config file with comments is refused; the other client still gets
	// its hook.
	if err := os.WriteFile(filepath.Join(home, ".cursor", "hooks.json"), []byte("// mine\n{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, _ := runCLI([]string{"hook", "install"}, "")
	if code != 1 || !strings.Contains(out, "Claude Code: added the edict hook") || !strings.Contains(out, "Cursor: failed") {
		t.Fatalf("exit %d, %q", code, out)
	}
}
