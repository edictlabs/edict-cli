package configfile

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var fixedNow = func() time.Time { return time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC) }

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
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

func noVerify([]byte, []byte) error         { return nil }
func noKeep([]byte, []byte) map[string]bool { return nil }

// TestReplaceDetectsConcurrentChange: when another program rewrites the
// file between read and rename, nothing is written.
func TestReplaceDetectsConcurrentChange(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "mcp.json")
	writeFile(t, path, "{\"theirs\": 2}")
	err := Replace(path, []byte("{\"theirs\": 1}"), true, []byte("{\"ours\": 1}"), 0o600)
	if err == nil || !strings.Contains(err.Error(), "another program changed") {
		t.Fatalf("err = %v", err)
	}
	if readFile(t, path) != "{\"theirs\": 2}" {
		t.Error("the other program's change was overwritten")
	}
	if m, _ := filepath.Glob(filepath.Join(dir, ".mcp.json.edict-*")); len(m) != 0 {
		t.Errorf("temporary file left behind: %v", m)
	}
	// A file that appeared after a read of "missing" is also not replaced.
	if err := Replace(path, nil, false, []byte("{}"), 0o600); err == nil {
		t.Error("a file created meanwhile was overwritten")
	}
	// A file removed after it was read is not recreated.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := Replace(path, []byte("{\"theirs\": 2}"), true, []byte("{}"), 0o600); err == nil {
		t.Error("a file removed meanwhile was recreated")
	}
}

func TestBackupNeverOverwrites(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "mcp.json")
	first, err := Backup(path, []byte("one"), 0o600, fixedNow())
	if err != nil {
		t.Fatal(err)
	}
	second, err := Backup(path, []byte("two"), 0o600, fixedNow())
	if err != nil {
		t.Fatal(err)
	}
	if first == second || readFile(t, first) != "one" || readFile(t, second) != "two" {
		t.Errorf("backups %s, %s", first, second)
	}
}

func TestEditWritesWithBackup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.json")
	writeFile(t, path, "{}\n")
	res, err := Edit(Change{
		Path:   path,
		Apply:  func([]byte) ([]byte, bool, error) { return []byte("{\"a\": 1}\n"), false, nil },
		Verify: noVerify, Keep: noKeep, Now: fixedNow,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Changed || res.Removed || res.Diff == "" {
		t.Errorf("result = %+v", res)
	}
	if readFile(t, path) != "{\"a\": 1}\n" {
		t.Error("file not written")
	}
	if res.Backup != path+".edict-backup-20261104T120000Z" || readFile(t, res.Backup) != "{}\n" {
		t.Errorf("backup %q", res.Backup)
	}
}

func TestEditRequiresEveryStep(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.json")
	apply := func([]byte) ([]byte, bool, error) { return []byte("{}\n"), false, nil }
	for name, c := range map[string]Change{
		"no path":   {Apply: apply, Verify: noVerify, Keep: noKeep},
		"no apply":  {Path: path, Verify: noVerify, Keep: noKeep},
		"no verify": {Path: path, Apply: apply, Keep: noKeep},
		"no keep":   {Path: path, Apply: apply, Verify: noVerify},
	} {
		if _, err := Edit(c); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Error("a refused edit wrote the file")
	}
}

func TestEditUnchangedWritesNothing(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "c.json")
	writeFile(t, path, "{}\n")
	res, err := Edit(Change{
		Path:   path,
		Apply:  func(old []byte) ([]byte, bool, error) { return old, false, nil },
		Verify: func([]byte, []byte) error { return errors.New("verify must not run") },
		Keep:   noKeep,
	})
	if err != nil || res.Changed {
		t.Fatalf("res %+v, err %v", res, err)
	}
	if m, _ := filepath.Glob(filepath.Join(dir, "*.edict-backup-*")); len(m) != 0 {
		t.Errorf("backup made for no change: %v", m)
	}
}

func TestEditVerifyRefuses(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.json")
	writeFile(t, path, "{}\n")
	_, err := Edit(Change{
		Path:   path,
		Apply:  func([]byte) ([]byte, bool, error) { return []byte("[]"), false, nil },
		Verify: func([]byte, []byte) error { return errors.New("bad edit") },
		Keep:   noKeep,
	})
	if err == nil || !strings.Contains(err.Error(), "refusing to write") {
		t.Fatalf("err = %v", err)
	}
	if readFile(t, path) != "{}\n" {
		t.Error("refused edit was written")
	}
}

func TestEditDryRun(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sub", "c.json")
	res, err := Edit(Change{
		Path:   path,
		Apply:  func([]byte) ([]byte, bool, error) { return []byte("{}\n"), false, nil },
		Verify: noVerify, Keep: noKeep, DryRun: true,
	})
	if err != nil || !res.Changed || !strings.HasPrefix(res.Diff, "--- /dev/null") {
		t.Fatalf("res %+v, err %v", res, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "sub")); !errors.Is(err, os.ErrNotExist) {
		t.Error("dry run created the directory")
	}
}

func TestEditRemove(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "edict.json")
	writeFile(t, path, "{\"version\": 1}\n")
	remove := func([]byte) ([]byte, bool, error) { return nil, true, nil }

	res, err := Edit(Change{Path: path, Apply: remove, Verify: noVerify, Keep: noKeep, DryRun: true})
	if err != nil || !res.Removed || !strings.Contains(res.Diff, "+++ /dev/null") {
		t.Fatalf("dry run: res %+v, err %v", res, err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal("dry run removed the file")
	}
	res, err = Edit(Change{Path: path, Apply: remove, Verify: noVerify, Keep: noKeep})
	if err != nil || !res.Removed || res.Backup != "" {
		t.Fatalf("res %+v, err %v", res, err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Error("file not removed")
	}
	// Removing a missing file is no change.
	res, err = Edit(Change{Path: path, Apply: remove, Verify: noVerify, Keep: noKeep})
	if err != nil || res.Changed {
		t.Fatalf("missing: res %+v, err %v", res, err)
	}
}

func TestRemoveDetectsConcurrentChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "edict.json")
	writeFile(t, path, "{\"theirs\": 2}")
	if err := removeFile(path, []byte("{\"theirs\": 1}")); err == nil || !strings.Contains(err.Error(), "another program changed") {
		t.Fatalf("err = %v", err)
	}
	if readFile(t, path) != "{\"theirs\": 2}" {
		t.Error("changed file was removed")
	}
}

func TestEditFollowsSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "real.json")
	link := filepath.Join(dir, "link.json")
	writeFile(t, target, "{}\n")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, err := Edit(Change{
		Path:   link,
		Apply:  func([]byte) ([]byte, bool, error) { return []byte("{\"a\": 1}\n"), false, nil },
		Verify: noVerify, Keep: noKeep, Now: fixedNow,
	}); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Error("the link was replaced")
	}
	if readFile(t, target) != "{\"a\": 1}\n" {
		t.Error("target not written")
	}
}
