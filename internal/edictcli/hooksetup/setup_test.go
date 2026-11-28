package hooksetup

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/edictlabs/edict-cli/internal/edictcli/configfile"
)

var fixedNow = func() time.Time { return time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC) }

const backupSuffix = ".edict-backup-20261104T120000Z"

func testLoc(t *testing.T) Locations {
	t.Helper()
	home := t.TempDir()
	ws := filepath.Join(home, "repo")
	if err := os.MkdirAll(filepath.Join(ws, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	return Locations{Home: home, Workspace: ws}
}

func pathFor(t *testing.T, id string, loc Locations) string {
	t.Helper()
	c, _ := ClientByID(id)
	p, err := c.path(loc)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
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

// TestInstallUninstallLeavesFileByteIdentical is the installer's acceptance
// check: on a real file with other settings and hooks, install then
// uninstall leaves the file byte for byte as it was, and each change is
// backed up first.
func TestInstallUninstallLeavesFileByteIdentical(t *testing.T) {
	for _, c := range Clients {
		t.Run(c.ID, func(t *testing.T) {
			loc := testLoc(t)
			path := pathFor(t, c.ID, loc)
			original := string(fill(t, c, "{\n  \"version\": 1,\n  \"theme\": \"dark\",\n  \"hooks\": {\n    \"Stop\": [\n      {\"command\": \"notify.sh\"}\n    ],\n    \"EVENT\": [\n      OTHER\n    ]\n  }\n}\n"))
			writeFile(t, path, original)

			o, err := Install(Options{Client: c.ID, Loc: loc, Now: fixedNow})
			if err != nil || o.Status != configfile.Added {
				t.Fatalf("install: %+v, %v", o, err)
			}
			if o.Backup != path+backupSuffix || readFile(t, o.Backup) != original {
				t.Errorf("install backup %q", o.Backup)
			}
			if !strings.Contains(readFile(t, path), Command(c.ID)) {
				t.Fatal("hook not written")
			}
			if o, err := Install(Options{Client: c.ID, Loc: loc, Now: fixedNow}); err != nil || o.Status != configfile.Unchanged || o.Backup != "" {
				t.Errorf("second install: %+v, %v", o, err)
			}

			o, err = Uninstall(Options{Client: c.ID, Loc: loc, Now: fixedNow})
			if err != nil || o.Status != configfile.Removed || o.FileRemoved {
				t.Fatalf("uninstall: %+v, %v", o, err)
			}
			if o.Backup == "" || !strings.Contains(readFile(t, o.Backup), Command(c.ID)) {
				t.Errorf("uninstall backup %q", o.Backup)
			}
			if got := readFile(t, path); got != original {
				t.Errorf("file not byte-identical after install and uninstall:\n--- before\n%s\n--- after\n%s", original, got)
			}
			if o, err := Uninstall(Options{Client: c.ID, Loc: loc}); err != nil || o.Status != configfile.Absent {
				t.Errorf("second uninstall: %+v, %v", o, err)
			}
		})
	}
}

// TestMissingFile: install creates the file; uninstall leaves the client's
// shared file in place without hooks, and deletes edict's own file.
func TestMissingFile(t *testing.T) {
	for _, c := range Clients {
		t.Run(c.ID, func(t *testing.T) {
			loc := testLoc(t)
			path := pathFor(t, c.ID, loc)
			o, err := Install(Options{Client: c.ID, Loc: loc, Now: fixedNow})
			if err != nil || o.Status != configfile.Added || o.Backup != "" {
				t.Fatalf("install: %+v, %v", o, err)
			}
			if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
				t.Fatalf("new file: %v %v", fi, err)
			}
			o, err = Uninstall(Options{Client: c.ID, Loc: loc, Now: fixedNow})
			if err != nil || o.Status != configfile.Removed || o.FileRemoved != c.owned {
				t.Fatalf("uninstall: %+v, %v", o, err)
			}
			_, statErr := os.Stat(path)
			if c.owned {
				if !errors.Is(statErr, os.ErrNotExist) || o.Backup != "" {
					t.Errorf("edict's own file not deleted cleanly: %v, backup %q", statErr, o.Backup)
				}
				return
			}
			if statErr != nil || strings.Contains(readFile(t, path), "edict") {
				t.Errorf("shared file: %v, %q", statErr, readFile(t, path))
			}
		})
	}
}

func TestDryRunWritesNothing(t *testing.T) {
	for _, c := range Clients {
		loc := testLoc(t)
		path := pathFor(t, c.ID, loc)
		o, err := Install(Options{Client: c.ID, Loc: loc, DryRun: true})
		if err != nil || o.Status != configfile.Added || !strings.HasPrefix(o.Diff, "--- /dev/null") {
			t.Fatalf("%s: %+v, %v", c.ID, o, err)
		}
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s: dry run created %s", c.ID, path)
		}
		original := string(fill(t, c, installInputs["installed"]))
		writeFile(t, path, original)
		o, err = Uninstall(Options{Client: c.ID, Loc: loc, DryRun: true})
		if err != nil || o.Status != configfile.Removed || o.Diff == "" {
			t.Fatalf("%s uninstall: %+v, %v", c.ID, o, err)
		}
		if readFile(t, path) != original {
			t.Errorf("%s: dry-run uninstall wrote the file", c.ID)
		}
		if m, _ := filepath.Glob(path + ".edict-backup-*"); len(m) != 0 {
			t.Errorf("%s: dry run made a backup", c.ID)
		}
	}
}

func TestRefusedFileIsUntouched(t *testing.T) {
	loc := testLoc(t)
	path := pathFor(t, "cursor", loc)
	original := "{\n  // comment\n  \"version\": 1\n}\n"
	writeFile(t, path, original)
	o, err := Install(Options{Client: "cursor", Loc: loc, Now: fixedNow})
	if err != nil || o.Status != configfile.Failed || !strings.Contains(o.Message, "not plain JSON") {
		t.Fatalf("%+v, %v", o, err)
	}
	if readFile(t, path) != original {
		t.Error("refused file was changed")
	}
	if m, _ := filepath.Glob(path + ".edict-backup-*"); len(m) != 0 {
		t.Error("refused file was backed up")
	}
}

func TestLocations(t *testing.T) {
	loc := testLoc(t)
	if got := pathFor(t, "claude-code", loc); got != filepath.Join(loc.Home, ".claude", "settings.json") {
		t.Errorf("claude-code: %s", got)
	}
	if got := pathFor(t, "codex", loc); got != filepath.Join(loc.Home, ".codex", "hooks.json") {
		t.Errorf("codex: %s", got)
	}
	if got := pathFor(t, "cursor", loc); got != filepath.Join(loc.Home, ".cursor", "hooks.json") {
		t.Errorf("cursor: %s", got)
	}
	if got := pathFor(t, "vscode", loc); got != filepath.Join(loc.Workspace, ".github", "hooks", "edict.json") {
		t.Errorf("vscode: %s", got)
	}
	loc.ClaudeConfigDir, loc.CodexHome = "/c", "/x"
	if got := pathFor(t, "claude-code", loc); got != filepath.Join("/c", "settings.json") {
		t.Errorf("CLAUDE_CONFIG_DIR: %s", got)
	}
	if got := pathFor(t, "codex", loc); got != filepath.Join("/x", "hooks.json") {
		t.Errorf("CODEX_HOME: %s", got)
	}
	loc.Workspace = ""
	o, err := Install(Options{Client: "vscode", Loc: loc})
	if err != nil || o.Status != configfile.Failed || !strings.Contains(o.Message, "--workspace") {
		t.Errorf("no workspace: %+v, %v", o, err)
	}
	if _, err := Install(Options{Client: "zed", Loc: loc}); err == nil {
		t.Error("unknown client accepted")
	}
}

func TestFindWorkspace(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	deep := filepath.Join(repo, "a", "b")
	if err := os.MkdirAll(deep, 0o700); err != nil {
		t.Fatal(err)
	}
	if got := FindWorkspace(deep); got != "" && strings.HasPrefix(got, root) {
		t.Errorf("no repository: %q", got)
	}
	// A worktree or submodule has a .git file, not a directory.
	writeFile(t, filepath.Join(repo, ".git"), "gitdir: /elsewhere\n")
	if got := FindWorkspace(deep); got != repo {
		t.Errorf("FindWorkspace = %q, want %q", got, repo)
	}
}

// TestFailClosedSettingsWritten checks the fail-closed part of each
// client's entry: Claude Code gets onFailure "block", Cursor failClosed
// true, and Codex and VS Code, which have no such setting, get none and
// say so.
func TestFailClosedSettingsWritten(t *testing.T) {
	for _, c := range Clients {
		doc, _, err := c.install(nil, c.entry(Command(c.ID)))
		if err != nil {
			t.Fatal(err)
		}
		s := string(doc)
		switch c.ID {
		case "claude-code":
			if !strings.Contains(s, `"onFailure": "block"`) || !strings.HasPrefix(c.FailClosed, "yes") {
				t.Errorf("claude-code: %s", s)
			}
		case "cursor":
			if !strings.Contains(s, `"failClosed": true`) || !strings.HasPrefix(c.FailClosed, "yes") {
				t.Errorf("cursor: %s", s)
			}
		case "codex":
			if strings.Contains(s, "fail") || !strings.HasPrefix(c.FailClosed, "no") {
				t.Errorf("codex: %s / %s", s, c.FailClosed)
			}
		case "vscode":
			if strings.Contains(s, "fail") || !strings.HasPrefix(c.FailClosed, "partly") {
				t.Errorf("vscode: %s / %s", s, c.FailClosed)
			}
		default:
			t.Errorf("no fail-closed expectation for %s", c.ID)
		}
	}
}

func TestRender(t *testing.T) {
	c, _ := ClientByID("codex")
	var b bytes.Buffer
	ok, err := Render(&b, Outcome{Client: c, Path: "/h/.codex/hooks.json", Status: configfile.Added, Backup: "/h/.codex/hooks.json" + backupSuffix, Diff: "--- a\n+++ b\n"}, false, true)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	out := b.String()
	for _, want := range []string{
		"Codex: added the edict hook in /h/.codex/hooks.json\n",
		"  backup: /h/.codex/hooks.json" + backupSuffix,
		"    --- a\n",
		"Fails closed: no:",
		"/hooks",
		"not a security boundary",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}

	b.Reset()
	v, _ := ClientByID("vscode")
	ok, _ = Render(&b, Outcome{Client: v, Path: "/r/.github/hooks/edict.json", Status: configfile.Removed, FileRemoved: true, Diff: "d\n"}, true, false)
	if !ok || !strings.Contains(b.String(), "would remove the edict hook from") || !strings.Contains(b.String(), "would be deleted") ||
		!strings.Contains(b.String(), "Dry run: nothing was written.") || strings.Contains(b.String(), "Fails closed") {
		t.Errorf("dry-run uninstall output:\n%s", b.String())
	}

	b.Reset()
	ok, _ = Render(&b, Outcome{Client: c, Status: configfile.Failed, Message: "boom"}, false, true)
	if ok || !strings.Contains(b.String(), "Codex: failed: boom") || strings.Contains(b.String(), "Fails closed") {
		t.Errorf("failure output:\n%s", b.String())
	}
}

// TestRepeatedInstallUninstallBoundsBackups: install and uninstall cycles
// on a file with other settings leave at most configfile.MaxBackups
// backups of it.
func TestRepeatedInstallUninstallBoundsBackups(t *testing.T) {
	loc := testLoc(t)
	path := pathFor(t, "claude-code", loc)
	writeFile(t, path, "{\n  \"theme\": \"dark\"\n}\n")
	n := 0
	now := func() time.Time {
		n++
		return fixedNow().Add(time.Duration(n) * time.Second)
	}
	opts := Options{Client: "claude-code", Loc: loc, Now: now}
	for i := 0; i < 4*configfile.MaxBackups; i++ {
		run := Install
		if i%2 == 1 {
			run = Uninstall
		}
		o, err := run(opts)
		if err != nil || o.Backup == "" || o.PruneErr != nil {
			t.Fatalf("cycle %d: %+v, %v", i, o, err)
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
