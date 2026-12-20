package hooksetup

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDetect(t *testing.T) {
	home := t.TempDir()
	loc := Locations{Home: home, ConfigDir: filepath.Join(home, "config")}
	ids := func(cs []Client) string {
		var out []string
		for _, c := range cs {
			out = append(out, c.ID)
		}
		return strings.Join(out, ",")
	}
	if found, notes := Detect(loc); len(found) != 0 || len(notes) != 0 {
		t.Fatalf("empty home: %v %v", found, notes)
	}
	for _, dir := range []string{".claude", ".codex", ".cursor", filepath.Join("config", "Code", "User")} {
		if err := os.MkdirAll(filepath.Join(home, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	found, notes := Detect(loc)
	if ids(found) != "claude-code,codex,cursor" || len(notes) != 1 || !strings.Contains(notes[0], "--workspace") {
		t.Fatalf("outside a repository: %s %v", ids(found), notes)
	}
	loc.Workspace = filepath.Join(home, "project")
	if found, notes = Detect(loc); ids(found) != "claude-code,codex,cursor,vscode" || len(notes) != 0 {
		t.Fatalf("inside a repository: %s %v", ids(found), notes)
	}
	// CLAUDE_CONFIG_DIR and CODEX_HOME replace the home directory paths.
	loc.ClaudeConfigDir = filepath.Join(home, "missing-claude")
	loc.CodexHome = filepath.Join(home, "missing-codex")
	if found, _ = Detect(loc); ids(found) != "cursor,vscode" {
		t.Fatalf("with moved config dirs: %s", ids(found))
	}
}
