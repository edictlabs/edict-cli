package configfile

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// clock returns a Now that moves one minute forward on every call.
func clock(start time.Time) func() time.Time {
	n := 0
	return func() time.Time {
		n++
		return start.Add(time.Duration(n) * time.Minute)
	}
}

func stampOf(t time.Time) string { return t.UTC().Format(backupStamp) }

// backupsOf lists the names in dir that are backups of base, sorted.
func backupsOf(t *testing.T, dir, base string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if _, ok := parseBackupName(base, e.Name()); ok {
			out = append(out, e.Name())
		}
	}
	slices.Sort(out)
	return out
}

func editTo(t *testing.T, path, content string, now func() time.Time) Result {
	t.Helper()
	res, err := Edit(Change{
		Path:   path,
		Apply:  func([]byte) ([]byte, bool, error) { return []byte(content), false, nil },
		Verify: noVerify, Keep: noKeep, Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.PruneErr != nil {
		t.Fatalf("prune: %v", res.PruneErr)
	}
	return res
}

// TestEditKeepsNewestBackups: many edits leave exactly MaxBackups backups,
// the newest ones, each holding the content it was made from.
func TestEditKeepsNewestBackups(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "mcp.json")
	writeFile(t, path, "v0")
	start := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	now := clock(start)
	const edits = 3 * MaxBackups
	for i := 1; i <= edits; i++ {
		editTo(t, path, fmt.Sprintf("v%d", i), now)
		want := min(i, MaxBackups)
		if got := backupsOf(t, dir, "mcp.json"); len(got) != want {
			t.Fatalf("after edit %d: %d backups, want %d: %v", i, len(got), want, got)
		}
	}
	got := backupsOf(t, dir, "mcp.json")
	for k, name := range got {
		// Edit i (1-based) backed up v(i-1) at start+i minutes.
		i := edits - MaxBackups + 1 + k
		want := "mcp.json" + backupInfix + stampOf(start.Add(time.Duration(i)*time.Minute))
		if name != want {
			t.Errorf("backup %d = %s, want %s", k, name, want)
		}
		if c := readFile(t, filepath.Join(dir, name)); c != fmt.Sprintf("v%d", i-1) {
			t.Errorf("%s holds %q", name, c)
		}
	}
}

// TestPruneOrdersSuffixesNumerically: backups made within one second carry
// -N suffixes, and -10 is newer than -9 even though it sorts first as text.
func TestPruneOrdersSuffixesNumerically(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "c.json")
	writeFile(t, path, "{}")
	for i := 0; i < 12; i++ {
		if _, err := Backup(path, []byte("x"), 0o600, fixedNow()); err != nil {
			t.Fatal(err)
		}
	}
	if err := pruneBackups(path, 3, "", fixedNow()); err != nil {
		t.Fatal(err)
	}
	base := "c.json" + backupInfix + stampOf(fixedNow())
	want := []string{base + "-10", base + "-11", base + "-9"}
	if got := backupsOf(t, dir, "c.json"); !slices.Equal(got, want) {
		t.Errorf("kept %v, want %v", got, want)
	}
}

// TestPruneTouchesOnlyOwnBackups: files that are not exactly this config
// file's backups, including look-alikes, another config's backups, a
// directory and a symlink with a backup's name, all survive, and the
// symlink's target is not touched.
func TestPruneTouchesOnlyOwnBackups(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	writeFile(t, path, "{}")
	old := stampOf(time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC))
	others := []string{
		"settings.json.bak",
		"settings.json" + backupInfix,
		"settings.json" + backupInfix + "garbage",
		"settings.json" + backupInfix + old + ".old",
		"settings.json" + backupInfix + old + "-0",
		"settings.json" + backupInfix + old + "-01",
		"settings.json" + backupInfix + old + "-100",
		"settings.json" + backupInfix + old + "-",
		"settings.json" + backupInfix + old + "-1a",
		"settings.json" + backupInfix + "20201301T000000Z",
		"settings.json" + backupInfix + "2020-01-01T000000",
		"xsettings.json" + backupInfix + old,
		"settings.local.json" + backupInfix + old,
		"settings.json.edict-backup-" + old + backupInfix + old,
		"." + "settings.json" + backupInfix + old,
	}
	for _, n := range others {
		writeFile(t, filepath.Join(dir, n), "keep")
	}
	dirLike := "settings.json" + backupInfix + stampOf(time.Date(2020, 1, 1, 0, 0, 1, 0, time.UTC))
	if err := os.Mkdir(filepath.Join(dir, dirLike), 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(outside, "precious")
	writeFile(t, target, "precious")
	linkLike := "settings.json" + backupInfix + stampOf(time.Date(2020, 1, 1, 0, 0, 2, 0, time.UTC))
	haveLink := os.Symlink(target, filepath.Join(dir, linkLike)) == nil

	now := clock(fixedNow())
	for i := 0; i < MaxBackups+3; i++ {
		editTo(t, path, fmt.Sprintf("v%d", i), now)
	}

	for _, n := range others {
		if got := readFile(t, filepath.Join(dir, n)); got != "keep" {
			t.Errorf("%s changed: %q", n, got)
		}
	}
	if fi, err := os.Lstat(filepath.Join(dir, dirLike)); err != nil || !fi.IsDir() {
		t.Errorf("directory with a backup's name removed: %v", err)
	}
	if haveLink {
		if fi, err := os.Lstat(filepath.Join(dir, linkLike)); err != nil || fi.Mode()&os.ModeSymlink == 0 {
			t.Errorf("symlink with a backup's name removed: %v", err)
		}
	}
	if readFile(t, target) != "precious" {
		t.Error("symlink target changed")
	}
	var real int
	for _, n := range backupsOf(t, dir, "settings.json") {
		if fi, err := os.Lstat(filepath.Join(dir, n)); err == nil && fi.Mode().IsRegular() {
			real++
		}
	}
	if real != MaxBackups {
		t.Errorf("%d regular backups, want %d", real, MaxBackups)
	}
}

// TestPruneLeavesOtherConfigsBackups: two config files in one directory
// keep their own backups; pruning one never removes the other's.
func TestPruneLeavesOtherConfigsBackups(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.json"), filepath.Join(dir, "a.json.d")
	writeFile(t, a, "a")
	writeFile(t, b, "b")
	now := clock(fixedNow())
	for i := 0; i < MaxBackups; i++ {
		editTo(t, b, fmt.Sprintf("b%d", i), now)
	}
	for i := 0; i < 2*MaxBackups; i++ {
		editTo(t, a, fmt.Sprintf("a%d", i), now)
	}
	if got := backupsOf(t, dir, "a.json.d"); len(got) != MaxBackups {
		t.Errorf("other config's backups: %v", got)
	}
	if got := backupsOf(t, dir, "a.json"); len(got) != MaxBackups {
		t.Errorf("own backups: %v", got)
	}
}

// TestPruneFollowsSymlinkedConfig: a symlinked config's backups sit next
// to its target and are pruned there; files named after the link stay.
func TestPruneFollowsSymlinkedConfig(t *testing.T) {
	linkDir, targetDir := t.TempDir(), t.TempDir()
	target := filepath.Join(targetDir, "real.json")
	link := filepath.Join(linkDir, "real.json")
	writeFile(t, target, "{}")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	old := filepath.Join(linkDir, "real.json"+backupInfix+stampOf(time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)))
	writeFile(t, old, "keep")
	now := clock(fixedNow())
	for i := 0; i < MaxBackups+2; i++ {
		editTo(t, link, fmt.Sprintf("v%d", i), now)
	}
	if got := backupsOf(t, targetDir, "real.json"); len(got) != MaxBackups {
		t.Errorf("target dir backups: %v", got)
	}
	if readFile(t, old) != "keep" {
		t.Error("file next to the link removed")
	}
}

// TestPruneKeepsCurrentWhenClockGoesBack: the backup an edit just made is
// kept even when its stamp is older than every other backup.
func TestPruneKeepsCurrentWhenClockGoesBack(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "c.json")
	writeFile(t, path, "v0")
	now := clock(fixedNow())
	for i := 1; i <= MaxBackups; i++ {
		editTo(t, path, fmt.Sprintf("v%d", i), now)
	}
	res := editTo(t, path, "late", func() time.Time { return time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC) })
	if readFile(t, res.Backup) != fmt.Sprintf("v%d", MaxBackups) {
		t.Fatalf("current backup %s missing or wrong", res.Backup)
	}
	if got := backupsOf(t, dir, "c.json"); len(got) != MaxBackups {
		t.Errorf("%d backups, want %d: %v", len(got), MaxBackups, got)
	}
}

// TestPruneOnRemove: deleting the file still bounds the backups left from
// earlier edits.
func TestPruneOnRemove(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "edict.json")
	writeFile(t, path, "v0")
	for i := 0; i < MaxBackups+2; i++ {
		if _, err := Backup(path, []byte("x"), 0o600, fixedNow().Add(time.Duration(i)*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	res, err := Edit(Change{
		Path:   path,
		Apply:  func([]byte) ([]byte, bool, error) { return nil, true, nil },
		Verify: noVerify, Keep: noKeep,
	})
	if err != nil || !res.Removed || res.PruneErr != nil {
		t.Fatalf("res %+v, err %v", res, err)
	}
	if got := backupsOf(t, dir, "edict.json"); len(got) != MaxBackups {
		t.Errorf("%d backups, want %d", len(got), MaxBackups)
	}
}

// TestNoPruneWithoutWrite: a dry run, an unchanged file, and a write that
// fails all leave every backup in place.
func TestNoPruneWithoutWrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "c.json")
	writeFile(t, path, "v0")
	const extra = MaxBackups + 3
	for i := 0; i < extra; i++ {
		if _, err := Backup(path, []byte("x"), 0o600, fixedNow().Add(-time.Duration(i+1)*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	set := func(c string) func([]byte) ([]byte, bool, error) {
		return func([]byte) ([]byte, bool, error) { return []byte(c), false, nil }
	}
	if _, err := Edit(Change{Path: path, Apply: set("v1"), Verify: noVerify, Keep: noKeep, DryRun: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := Edit(Change{Path: path, Apply: set("v0"), Verify: noVerify, Keep: noKeep}); err != nil {
		t.Fatal(err)
	}
	// Another program rewrites the file after edict read it, so Replace
	// refuses and nothing is written.
	_, err := Edit(Change{
		Path: path,
		Apply: func([]byte) ([]byte, bool, error) {
			writeFile(t, path, "theirs")
			return []byte("v1"), false, nil
		},
		Verify: noVerify, Keep: noKeep, Now: fixedNow,
	})
	if !errors.Is(err, errChanged) {
		t.Fatalf("err = %v", err)
	}
	// The failed edit's own backup stays too, so extra+1.
	if got := backupsOf(t, dir, "c.json"); len(got) != extra+1 {
		t.Errorf("%d backups, want %d", len(got), extra+1)
	}
}

// TestPruneFailureIsReportedNotFatal: when a backup cannot be removed the
// edit is still written and reported, with the removal error in PruneErr,
// and every other old backup is still tried.
func TestPruneFailureIsReportedNotFatal(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "c.json")
	writeFile(t, path, "v0")
	for i := 0; i < MaxBackups+2; i++ {
		if _, err := Backup(path, []byte("x"), 0o600, fixedNow().Add(-time.Duration(i+1)*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	boom := errors.New("boom")
	var tried []string
	orig := removeBackup
	t.Cleanup(func() { removeBackup = orig })
	removeBackup = func(name string) error {
		tried = append(tried, name)
		return boom
	}

	res, err := Edit(Change{
		Path:   path,
		Apply:  func([]byte) ([]byte, bool, error) { return []byte("v1"), false, nil },
		Verify: noVerify, Keep: noKeep, Now: fixedNow,
	})
	if err != nil || !res.Changed || res.Backup == "" {
		t.Fatalf("res %+v, err %v", res, err)
	}
	if !errors.Is(res.PruneErr, boom) || !strings.Contains(res.PruneErr.Error(), path) {
		t.Errorf("PruneErr = %v", res.PruneErr)
	}
	if readFile(t, path) != "v1" {
		t.Error("edit not written")
	}
	// MaxBackups+2 old ones plus the new one: three over the bound.
	if len(tried) != 3 {
		t.Errorf("tried %d removals, want 3: %v", len(tried), tried)
	}
}

func TestParseBackupNameRoundTrips(t *testing.T) {
	for i := 0; i <= maxBackupSuffix; i++ {
		name := "f.json" + backupInfix + stampOf(fixedNow())
		if i > 0 {
			name = fmt.Sprintf("%s-%d", name, i)
		}
		b, ok := parseBackupName("f.json", name)
		if !ok || b.n != i || b.name != name {
			t.Errorf("%s: %+v %v", name, b, ok)
		}
	}
}

// TestPruneRemovesFutureStampsFirst: backups stamped after now (made while
// the clock was set ahead) are pruned before real ones, so they cannot
// keep their copies forever while recent backups are dropped.
func TestPruneRemovesFutureStampsFirst(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "c.json")
	writeFile(t, path, "v0")
	var future []string
	for i := 0; i < 3; i++ {
		name, err := Backup(path, []byte("ahead"), 0o600, time.Date(2099, 1, 1, 0, i, 0, 0, time.UTC))
		if err != nil {
			t.Fatal(err)
		}
		future = append(future, name)
	}
	now := clock(fixedNow())
	for i := 1; i <= MaxBackups; i++ {
		editTo(t, path, fmt.Sprintf("v%d", i), now)
	}
	for _, name := range future {
		if _, err := os.Lstat(name); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("future-stamped %s kept: %v", name, err)
		}
	}
	if got := backupsOf(t, dir, "c.json"); len(got) != MaxBackups {
		t.Errorf("%d backups, want %d: %v", len(got), MaxBackups, got)
	}
}

// TestPruneKeepsCurrentOnUncleanPath: the just-made backup is recognised
// by name even when the config path is not in clean form.
func TestPruneKeepsCurrentOnUncleanPath(t *testing.T) {
	dir := t.TempDir()
	path := dir + string(os.PathSeparator) + "." + string(os.PathSeparator) + "c.json"
	writeFile(t, path, "v0")
	now := clock(fixedNow())
	for i := 1; i <= MaxBackups; i++ {
		editTo(t, path, fmt.Sprintf("v%d", i), now)
	}
	res := editTo(t, path, "late", func() time.Time { return time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC) })
	if readFile(t, res.Backup) != fmt.Sprintf("v%d", MaxBackups) {
		t.Fatalf("current backup %s missing or wrong", res.Backup)
	}
}

// TestUnlinkFileNeverRemovesDirectory: the removal pruning uses refuses an
// empty directory, which os.Remove would delete.
func TestUnlinkFileNeverRemovesDirectory(t *testing.T) {
	d := filepath.Join(t.TempDir(), "c.json"+backupInfix+stampOf(fixedNow()))
	if err := os.Mkdir(d, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := unlinkFile(d); err == nil {
		t.Error("unlinkFile removed a directory")
	}
	if fi, err := os.Stat(d); err != nil || !fi.IsDir() {
		t.Errorf("directory gone: %v", err)
	}
	f := filepath.Join(t.TempDir(), "f")
	writeFile(t, f, "x")
	if err := unlinkFile(f); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(f); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("file not removed: %v", err)
	}
}
