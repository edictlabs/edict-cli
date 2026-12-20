package agents

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDetect(t *testing.T) {
	home := t.TempDir()
	p := Paths{Home: home, ConfigDir: filepath.Join(home, "config")}
	checks := map[string]func(Paths) bool{"claude": ClaudeCode, "codex": Codex, "cursor": Cursor, "vscode": VSCode, "desktop": ClaudeDesktop}
	for name, f := range checks {
		if f(p) {
			t.Errorf("%s found in an empty home", name)
		}
	}
	for _, dir := range []string{".claude", ".codex", ".cursor", "config/Code/User", "config/Claude"} {
		if err := os.MkdirAll(filepath.Join(home, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for name, f := range checks {
		if !f(p) {
			t.Errorf("%s not found", name)
		}
	}
	p.ClaudeConfigDir, p.CodexHome = filepath.Join(home, "elsewhere"), filepath.Join(home, "elsewhere")
	if ClaudeCode(p) || Codex(p) {
		t.Error("the home directories were read although CLAUDE_CONFIG_DIR and CODEX_HOME point elsewhere")
	}
	if VSCode(Paths{Home: home}) || ClaudeDesktop(Paths{Home: home}) {
		t.Error("found without a user config directory")
	}
}
