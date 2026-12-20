package edictcli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/edictlabs/edict-cli/internal/edictcli/hooksetup"
	"github.com/edictlabs/edict-cli/internal/edictcli/mcpsetup"
)

// Uninstall without --client leaves the repository's VS Code hook unless
// a person says yes at a terminal.
func TestUninstallWithoutClientKeepsTheRepositoryHook(t *testing.T) {
	home, repo := isolateHooks(t)
	vscodeInstalled(t, home)
	file := filepath.Join(repo, ".github", "hooks", "edict.json")
	if code, _, _ := runCLI([]string{"hook", "install", "--client", "vscode"}, ""); code != 0 {
		t.Fatal("install failed")
	}
	code, out, _ := runCLI([]string{"hook", "uninstall"}, "")
	if code != 0 || !strings.Contains(out, "Use --client vscode to remove it") {
		t.Fatalf("no terminal: exit %d, %q", code, out)
	}
	if _, err := os.Stat(file); err != nil {
		t.Fatalf("the repository file was removed without a yes: %v", err)
	}
	testTerminal = true
	t.Cleanup(func() { testTerminal = false })
	if code, out, _ = runCLI([]string{"hook", "uninstall"}, "yes\n"); code != 0 || !strings.Contains(out, "VS Code: removed the edict hook") {
		t.Fatalf("yes: exit %d, %q", code, out)
	}
}

// Only VS Code's hook is a repository file; only Codex opens a browser.
func TestClientProperties(t *testing.T) {
	for _, c := range hooksetup.Clients {
		if c.RepositoryFile != (c.ID == "vscode") {
			t.Errorf("%s RepositoryFile = %v", c.ID, c.RepositoryFile)
		}
	}
	for _, c := range mcpsetup.Clients {
		if c.OpensBrowser != (c.ID == "codex") {
			t.Errorf("%s OpensBrowser = %v", c.ID, c.OpensBrowser)
		}
	}
	if _, err := mcpsetup.Select(nil, mcpsetup.Locations{Home: t.TempDir()}); !errors.Is(err, mcpsetup.ErrNoClient) {
		t.Errorf("nothing installed: %v", err)
	}
}
