package mcpsetup

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/edictlabs/edict-cli/internal/edictcli/configfile"
)

var fixedNow = func() time.Time { return time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC) }

const backupSuffix = ".edict-backup-20261104T120000Z"

// testLoc lays out a home and config directory with the given clients
// installed (their directories present).
func testLoc(t *testing.T, installed ...string) Locations {
	t.Helper()
	home := t.TempDir()
	loc := Locations{Home: home, ConfigDir: filepath.Join(home, "config")}
	for _, id := range installed {
		var dir string
		switch id {
		case "claude-code":
			dir = filepath.Join(home, ".claude")
		case "cursor":
			dir = filepath.Join(home, ".cursor")
		case "vscode":
			dir = filepath.Join(loc.ConfigDir, "Code", "User")
		case "claude-desktop":
			dir = filepath.Join(loc.ConfigDir, "Claude")
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return loc
}

func writeFile(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func statuses(out []Outcome) map[string]Status {
	m := map[string]Status{}
	for _, o := range out {
		m[o.Client.ID] = o.Status
	}
	return m
}

func TestInstallDetectsAndWrites(t *testing.T) {
	loc := testLoc(t, "claude-code", "cursor", "vscode", "claude-desktop")
	claudeJSON := filepath.Join(loc.Home, ".claude.json")
	original := "{\n  \"numStartups\": 3,\n  \"mcpServers\": {\n    \"github\": {\"type\": \"http\", \"url\": \"https://api.githubcopilot.com/mcp/\"}\n  }\n}\n"
	writeFile(t, claudeJSON, original, 0o644)

	out, err := Install(Options{MCPURL: testURL, Loc: loc, Now: fixedNow})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]Status{"claude-code": Added, "cursor": Added, "vscode": Added, "claude-desktop": Manual}
	if got := statuses(out); !mapsEqual(got, want) {
		t.Fatalf("statuses = %v, want %v", got, want)
	}

	// The existing file: backed up byte for byte with its mode, edited in
	// place with its mode kept, other servers kept.
	if got := readFile(t, claudeJSON+backupSuffix); got != original {
		t.Errorf("backup = %q", got)
	}
	if runtime.GOOS != "windows" {
		for _, p := range []string{claudeJSON, claudeJSON + backupSuffix} {
			fi, err := os.Stat(p)
			if err != nil {
				t.Fatal(err)
			}
			if fi.Mode().Perm() != 0o644 {
				t.Errorf("%s mode = %v, want 0644", p, fi.Mode().Perm())
			}
		}
	}
	var doc struct {
		NumStartups int                        `json:"numStartups"`
		MCPServers  map[string]json.RawMessage `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(readFile(t, claudeJSON)), &doc); err != nil {
		t.Fatal(err)
	}
	same, err := configfile.ValueEqual(doc.MCPServers["edict"], httpEntry{Type: "http", URL: testURL})
	if err != nil || !same || doc.NumStartups != 3 || len(doc.MCPServers) != 2 {
		t.Errorf("claude.json = %s", readFile(t, claudeJSON))
	}

	// New files: created 0600, no backup.
	cursor := filepath.Join(loc.Home, ".cursor", "mcp.json")
	vscode := filepath.Join(loc.ConfigDir, "Code", "User", "mcp.json")
	if got := readFile(t, cursor); got != "{\n  \"mcpServers\": {\n    \"edict\": {\n      \"url\": \""+testURL+"\"\n    }\n  }\n}\n" {
		t.Errorf("cursor = %q", got)
	}
	if got := readFile(t, vscode); got != "{\n  \"servers\": {\n    \"edict\": {\n      \"type\": \"http\",\n      \"url\": \""+testURL+"\"\n    }\n  }\n}\n" {
		t.Errorf("vscode = %q", got)
	}
	for _, o := range out {
		if o.Client.ID == "cursor" && o.Backup != "" {
			t.Errorf("a new file got a backup: %s", o.Backup)
		}
	}
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(cursor)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Errorf("new file mode = %v, want 0600", fi.Mode().Perm())
		}
	}

	// Idempotent: nothing changes, no new backup.
	out, err = Install(Options{MCPURL: testURL, Loc: loc, Now: func() time.Time { return fixedNow().Add(time.Hour) }})
	if err != nil {
		t.Fatal(err)
	}
	want = map[string]Status{"claude-code": Unchanged, "cursor": Unchanged, "vscode": Unchanged, "claude-desktop": Manual}
	if got := statuses(out); !mapsEqual(got, want) {
		t.Fatalf("second run statuses = %v", got)
	}
	backups, err := filepath.Glob(filepath.Join(loc.Home, ".claude.json.edict-backup-*"))
	if err != nil || len(backups) != 1 {
		t.Errorf("backups after second run = %v, %v", backups, err)
	}
	if strings.Contains(readFile(t, claudeJSON), "token") || strings.Contains(readFile(t, cursor), "header") {
		t.Error("a credential field was written")
	}
}

func TestUninstall(t *testing.T) {
	loc := testLoc(t, "cursor")
	cursor := filepath.Join(loc.Home, ".cursor", "mcp.json")
	original := "{\n  \"mcpServers\": {\n    \"github\": {\"url\": \"https://y\"}\n  }\n}\n"
	writeFile(t, cursor, original, 0o600)
	if _, err := Install(Options{MCPURL: testURL, Loc: loc, Now: fixedNow}); err != nil {
		t.Fatal(err)
	}
	installed := readFile(t, cursor)

	later := func() time.Time { return fixedNow().Add(time.Minute) }
	out, err := Uninstall(Options{Loc: loc, Now: later})
	if err != nil {
		t.Fatal(err)
	}
	if out[0].Status != Removed || out[0].Diff == "" {
		t.Fatalf("outcome = %+v", out[0])
	}
	if got := readFile(t, cursor); got != original {
		t.Errorf("after uninstall = %q, want the original back", got)
	}
	if got := readFile(t, out[0].Backup); got != installed {
		t.Errorf("uninstall backup = %q", got)
	}
	out, err = Uninstall(Options{Loc: loc, Now: later})
	if err != nil || out[0].Status != Absent {
		t.Fatalf("second uninstall = %+v, %v", out, err)
	}
	// A client with no file is absent and nothing is created.
	missing := testLoc(t, "vscode")
	out, err = Uninstall(Options{Loc: missing})
	if err != nil || out[0].Status != Absent {
		t.Fatalf("uninstall without a file = %+v, %v", out, err)
	}
	if _, err := os.Stat(filepath.Join(missing.ConfigDir, "Code", "User", "mcp.json")); !os.IsNotExist(err) {
		t.Error("uninstall created a file")
	}
}

func TestDryRunWritesNothing(t *testing.T) {
	loc := testLoc(t, "claude-code", "cursor")
	claudeJSON := filepath.Join(loc.Home, ".claude.json")
	original := "{\"mcpServers\": {}}"
	writeFile(t, claudeJSON, original, 0o600)
	out, err := Install(Options{MCPURL: testURL, Loc: loc, DryRun: true, Now: fixedNow})
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range out {
		if o.Status != Added || o.Diff == "" || o.Backup != "" {
			t.Errorf("%s: %+v", o.Client.ID, o)
		}
	}
	if readFile(t, claudeJSON) != original {
		t.Error("dry run changed the file")
	}
	if _, err := os.Stat(filepath.Join(loc.Home, ".cursor", "mcp.json")); !os.IsNotExist(err) {
		t.Error("dry run created a file")
	}
	if m, _ := filepath.Glob(filepath.Join(loc.Home, "*.edict-*")); len(m) != 0 {
		t.Errorf("dry run left files: %v", m)
	}
}

func TestSymlinkedConfigKeepsLink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	loc := testLoc(t, "cursor")
	real := filepath.Join(loc.Home, "dotfiles", "cursor-mcp.json")
	writeFile(t, real, "{}\n", 0o600)
	link := filepath.Join(loc.Home, ".cursor", "mcp.json")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if _, err := Install(Options{MCPURL: testURL, Loc: loc, Now: fixedNow}); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Lstat(link)
	if err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("the symlink was replaced: %v", err)
	}
	if !strings.Contains(readFile(t, real), testURL) {
		t.Error("the link target was not updated")
	}
	if _, err := os.Stat(real + backupSuffix); err != nil {
		t.Errorf("no backup next to the target: %v", err)
	}
}

func TestRefusedFileIsUntouched(t *testing.T) {
	loc := testLoc(t, "vscode")
	vscode := filepath.Join(loc.ConfigDir, "Code", "User", "mcp.json")
	jsonc := "{\n  // my servers\n  \"servers\": {}\n}\n"
	writeFile(t, vscode, jsonc, 0o600)
	out, err := Install(Options{MCPURL: testURL, Loc: loc, Now: fixedNow})
	if err != nil {
		t.Fatal(err)
	}
	if out[0].Status != Failed || !strings.Contains(out[0].Message, "comments") {
		t.Fatalf("outcome = %+v", out[0])
	}
	if readFile(t, vscode) != jsonc {
		t.Error("a refused file was changed")
	}
	if m, _ := filepath.Glob(vscode + ".edict-*"); len(m) != 0 {
		t.Errorf("refused file got a backup: %v", m)
	}
}

func TestClaudeConfigDir(t *testing.T) {
	loc := testLoc(t)
	loc.ClaudeConfigDir = filepath.Join(loc.Home, "alt-claude")
	if err := os.MkdirAll(loc.ClaudeConfigDir, 0o700); err != nil {
		t.Fatal(err)
	}
	out, err := Install(Options{MCPURL: testURL, Loc: loc, Clients: []string{"claude-code"}, Now: fixedNow})
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(loc.ClaudeConfigDir, ".claude.json"); out[0].Path != want || out[0].Status != Added {
		t.Fatalf("outcome = %+v, want path %s", out[0], want)
	}
}

func TestMissingConfigDirFails(t *testing.T) {
	loc := testLoc(t)
	loc.ConfigDir = ""
	out, err := Install(Options{MCPURL: testURL, Loc: loc, Clients: []string{"vscode"}})
	if err != nil {
		t.Fatal(err)
	}
	if out[0].Status != Failed || !strings.Contains(out[0].Message, "config directory") {
		t.Fatalf("outcome = %+v", out[0])
	}
}

func TestSelect(t *testing.T) {
	if _, err := Select(nil, testLoc(t)); err == nil || !strings.Contains(err.Error(), "--client") {
		t.Errorf("no clients detected: err = %v", err)
	}
	if _, err := Select([]string{"emacs"}, testLoc(t)); err == nil || !strings.Contains(err.Error(), "unknown client") {
		t.Errorf("unknown client: err = %v", err)
	}
	got, err := Select([]string{"cursor", "cursor", "claude-code"}, testLoc(t))
	if err != nil || len(got) != 2 || got[0].ID != "cursor" || got[1].ID != "claude-code" {
		t.Errorf("explicit list = %v, %v", got, err)
	}
	if _, err := Install(Options{Loc: testLoc(t, "cursor")}); err == nil {
		t.Error("install without an MCP URL was accepted")
	}
}

func TestMCPURL(t *testing.T) {
	cases := []struct {
		in, want, err string
	}{
		{in: "https://platform.edictlabs.ai", want: "https://platform.edictlabs.ai/api/v1/mcp"},
		{in: "https://platform.edictlabs.ai/", want: "https://platform.edictlabs.ai/api/v1/mcp"},
		{in: "https://edict.example.com:8443", want: "https://edict.example.com:8443/api/v1/mcp"},
		{in: "http://localhost:8080", want: "http://localhost:8080/api/v1/mcp"},
		{in: "http://127.0.0.1:8080", want: "http://127.0.0.1:8080/api/v1/mcp"},
		{in: "http://[::1]:8080", want: "http://[::1]:8080/api/v1/mcp"},
		{in: "http://platform.edictlabs.ai", err: "https"},
		{in: "ftp://platform.edictlabs.ai", err: "https"},
		{in: "https://user:pass@platform.edictlabs.ai", err: "user name or password"},
		{in: "https://platform.edictlabs.ai/api/v1/mcp", err: "no path"},
		{in: "https://platform.edictlabs.ai?x=1", err: "no path"},
		{in: "https://platform.edictlabs.ai#f", err: "no path"},
		{in: "platform.edictlabs.ai", err: "origin"},
		{in: "", err: "origin"},
		{in: "https://%zz", err: "edict URL"},
	}
	for _, tc := range cases {
		got, err := MCPURL(tc.in)
		origin, originErr := Origin(tc.in)
		if tc.err != "" {
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("MCPURL(%q) err = %v, want %q", tc.in, err, tc.err)
			}
			if originErr == nil || !strings.Contains(originErr.Error(), tc.err) {
				t.Errorf("Origin(%q) err = %v, want %q", tc.in, originErr, tc.err)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("MCPURL(%q) = %q, %v; want %q", tc.in, got, err, tc.want)
		}
		// Origin applies the same checks and returns the origin alone.
		if wantOrigin := strings.TrimSuffix(tc.want, MCPPath); originErr != nil || origin != wantOrigin {
			t.Errorf("Origin(%q) = %q, %v; want %q", tc.in, origin, originErr, wantOrigin)
		}
	}
}

func TestRender(t *testing.T) {
	cursor, _ := clientByID("cursor")
	desktop, _ := clientByID("claude-desktop")
	vscode, _ := clientByID("vscode")
	outcomes := []Outcome{
		{Client: cursor, Path: "/h/.cursor/mcp.json", Status: Added, Backup: "/h/.cursor/mcp.json.edict-backup-x", Diff: "--- a\n+++ b\n"},
		{Client: desktop, Status: Manual, Message: desktop.manual(testURL)},
		{Client: vscode, Path: "/c/mcp.json", Status: Failed, Message: "boom"},
	}
	var b bytes.Buffer
	ok, err := Render(&b, outcomes, false)
	if err != nil || ok {
		t.Fatalf("ok = %v, err = %v; want a failure reported", ok, err)
	}
	out := b.String()
	for _, want := range []string{
		"Cursor: added the edict entry in /h/.cursor/mcp.json\n",
		"  backup: /h/.cursor/mcp.json.edict-backup-x\n",
		"    --- a\n",
		"Claude Desktop: set up by hand. ", "Add custom connector", testURL,
		"VS Code: failed: boom\n",
		"No token is written",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	b.Reset()
	ok, err = Render(&b, outcomes[:1], true)
	if err != nil || !ok || !strings.Contains(b.String(), "would add") || !strings.Contains(b.String(), "Dry run: nothing was written.") || strings.Contains(b.String(), "No token") {
		t.Errorf("dry run output:\n%s", b.String())
	}
	if strings.ContainsRune(out, '\u2014') {
		t.Error("output contains an em dash")
	}
}

func mapsEqual(a, b map[string]Status) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// TestRepeatedInstallUninstallBoundsBackups: install and uninstall cycles
// leave at most configfile.MaxBackups backups of the client's file, so the
// other servers' entries are copied into no more than that many.
func TestRepeatedInstallUninstallBoundsBackups(t *testing.T) {
	loc := testLoc(t, "cursor")
	path := filepath.Join(loc.Home, ".cursor", "mcp.json")
	writeFile(t, path, "{\n  \"mcpServers\": {\n    \"other\": {\"url\": \"https://example.com/mcp\", \"headers\": {\"Authorization\": \"Bearer t\"}}\n  }\n}\n", 0o600)
	n := 0
	now := func() time.Time {
		n++
		return fixedNow().Add(time.Duration(n) * time.Second)
	}
	opts := Options{Clients: []string{"cursor"}, MCPURL: testURL, Loc: loc, Now: now}
	for i := 0; i < 4*configfile.MaxBackups; i++ {
		run := Install
		if i%2 == 1 {
			run = Uninstall
		}
		out, err := run(opts)
		if err != nil || len(out) != 1 || out[0].Backup == "" || out[0].PruneErr != nil {
			t.Fatalf("cycle %d: %+v, %v", i, out, err)
		}
	}
	got, err := filepath.Glob(path + ".edict-backup-*")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != configfile.MaxBackups {
		t.Errorf("%d backups, want %d: %v", len(got), configfile.MaxBackups, got)
	}
}
