// Package configfile edits the JSON config files of developers' coding
// agents and MCP clients for the edict CLI: the MCP setup helper
// and the hook installer both write through it.
//
// Every edit preserves every byte it does not need to change, is verified
// by the caller before anything is written, is shown as a diff with other
// entries' string values redacted, backs the file up first, and is atomic
// (a temporary file renamed into place). Nothing is written on a dry run.
// After a successful write edict keeps only the newest MaxBackups of its
// own backups of that file.
package configfile

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// MaxBytes bounds the config files edict reads. Claude Code's
// ~/.claude.json grows with project history, so the bound is generous.
const MaxBytes = 64 << 20

// MaxBackups is how many of its own backups edict keeps per config file.
// Every change makes one, so five covers an install, a few re-runs and an
// uninstall: enough to undo any recent edict edit by hand. The bound
// matters because a client's config often holds other MCP servers' bearer
// tokens, and every backup is one more copy of them; unbounded, 120
// install and uninstall cycles left 238 copies.
const MaxBackups = 5

// A backup is named NAME.edict-backup-STAMP, with -N (1 to
// maxBackupSuffix) added when a backup with the same stamp exists. Backup
// writes these names and pruneBackups deletes only names that parse back
// to exactly this form.
const (
	backupInfix     = ".edict-backup-"
	backupStamp     = "20060102T150405Z"
	maxBackupSuffix = 99
)

// Status is what an install or uninstall did to one client's entry.
type Status string

// Statuses.
const (
	Added     Status = "added"
	Updated   Status = "updated"
	Unchanged Status = "unchanged"
	Removed   Status = "removed"
	Absent    Status = "absent"
	Failed    Status = "failed"
)

// Change is one edit to one config file.
type Change struct {
	// Path is the file as the developer knows it. A symlink is followed
	// and its target edited, so the link is kept.
	Path string
	// Apply returns the new content for the current content, which is nil
	// when the file does not exist. Returning the content unchanged means
	// there is nothing to do. remove asks for the file to be deleted
	// instead; callers ask for that only when the file holds nothing but
	// what edict itself wrote, so a removal is not backed up.
	Apply func(old []byte) (next []byte, remove bool, err error)
	// Verify checks the edit before anything is written. A non-nil error
	// refuses the edit.
	Verify func(old, next []byte) error
	// Keep returns the string values the printed diff may show; every
	// other string value is redacted.
	Keep func(old, next []byte) map[string]bool
	// DryRun computes the diff and writes nothing.
	DryRun bool
	// Now stamps backup names. Nil means time.Now.
	Now func() time.Time
}

// Result is what an edit did, or would do on a dry run.
type Result struct {
	// Changed reports whether the file changes.
	Changed bool
	// Removed reports whether the file is deleted.
	Removed bool
	// Backup is the copy of the file made before it was changed.
	Backup string
	// Diff is the change as a unified diff, set whenever Changed is.
	Diff string
	// PruneErr is why older backups could not all be removed after the
	// write. The edit itself succeeded; callers report this as a warning.
	PruneErr error
}

// Edit applies c to its file.
func Edit(c Change) (Result, error) {
	if c.Path == "" {
		return Result{}, errors.New("no config file path")
	}
	if c.Apply == nil || c.Verify == nil || c.Keep == nil {
		// Every edit is verified and every diff redacted; an edit without
		// those steps is refused rather than written unchecked.
		return Result{}, errors.New("config edit is missing its apply, verify or keep step")
	}
	target, err := Resolve(c.Path)
	if err != nil {
		return Result{}, err
	}
	data, mode, existed, err := Read(target)
	if err != nil {
		return Result{}, err
	}
	next, remove, err := c.Apply(data)
	if err != nil {
		return Result{}, fmt.Errorf("%s: %w", c.Path, err)
	}
	if remove {
		if !existed {
			return Result{}, nil
		}
		next = nil
	} else if bytes.Equal(next, data) {
		return Result{}, nil
	}
	if err := c.Verify(data, next); err != nil {
		return Result{}, fmt.Errorf("%s: refusing to write, the edit did not check out: %w", c.Path, err)
	}
	res := Result{Changed: true, Removed: remove, Diff: UnifiedDiff(c.Path, data, next, c.Keep(data, next))}
	if c.DryRun {
		return res, nil
	}
	now := time.Now
	if c.Now != nil {
		now = c.Now
	}
	at := now()
	if remove {
		if err := removeFile(target, data); err != nil {
			return Result{}, err
		}
		// The file is gone, but backups of it from earlier edits are not;
		// they are bounded the same way.
		res.PruneErr = pruneBackups(target, MaxBackups, "", at)
		return res, nil
	}
	if !existed {
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return Result{}, fmt.Errorf("create %s: %w", filepath.Dir(target), err)
		}
	} else {
		backup, err := Backup(target, data, mode, at)
		if err != nil {
			return Result{}, err
		}
		res.Backup = backup
	}
	if err := Replace(target, data, existed, next, mode); err != nil {
		return Result{}, err
	}
	// Pruning runs only once the new content is in place, so a failed
	// write never costs a backup.
	res.PruneErr = pruneBackups(target, MaxBackups, filepath.Base(res.Backup), at)
	return res, nil
}

// Resolve follows a symlinked config file (common with dotfile managers)
// so the target is edited and the link is kept.
func Resolve(path string) (string, error) {
	fi, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return path, nil
	}
	if err != nil {
		return "", err
	}
	if fi.Mode()&fs.ModeSymlink == 0 {
		return path, nil
	}
	target, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", fmt.Errorf("%s is a symlink that does not resolve: %w", path, err)
	}
	return target, nil
}

// Read reads a config file. A missing file is empty.
func Read(path string) (data []byte, mode fs.FileMode, existed bool, err error) {
	fi, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, 0o600, false, nil
	}
	if err != nil {
		return nil, 0, false, err
	}
	if !fi.Mode().IsRegular() {
		return nil, 0, false, fmt.Errorf("%s is not a regular file", path)
	}
	if fi.Size() > MaxBytes {
		return nil, 0, false, fmt.Errorf("%s is larger than %d bytes; edit it by hand", path, MaxBytes)
	}
	data, err = os.ReadFile(path)
	if err != nil {
		return nil, 0, false, err
	}
	return data, fi.Mode().Perm(), true, nil
}

// Backup copies the original file next to it before any change. The name
// carries a UTC timestamp; an existing backup is never overwritten.
func Backup(path string, data []byte, mode fs.FileMode, now time.Time) (string, error) {
	base := path + backupInfix + now.UTC().Format(backupStamp)
	for i := 0; i <= maxBackupSuffix; i++ {
		name := base
		if i > 0 {
			name = fmt.Sprintf("%s-%d", base, i)
		}
		f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("back up %s: %w", path, err)
		}
		_, werr := f.Write(data)
		serr := f.Sync()
		cerr := f.Close()
		if err := errors.Join(werr, serr, cerr); err != nil {
			return "", errors.Join(fmt.Errorf("back up %s: %w", path, err), os.Remove(name))
		}
		return name, nil
	}
	return "", fmt.Errorf("back up %s: too many backups with the same timestamp", path)
}

// backupName is one of edict's backups of a config file, ordered by its
// stamp and then its -N suffix, which is the order Backup made them in
// while the clock moved forward.
type backupName struct {
	name  string
	stamp string
	n     int
}

// parseBackupName reports whether name is exactly a name Backup gives a
// backup of the file called base, and if so its stamp and suffix.
func parseBackupName(base, name string) (backupName, bool) {
	rest, ok := strings.CutPrefix(name, base+backupInfix)
	if !ok || len(rest) < len(backupStamp) {
		return backupName{}, false
	}
	stamp, suffix := rest[:len(backupStamp)], rest[len(backupStamp):]
	t, err := time.Parse(backupStamp, stamp)
	if err != nil || t.Format(backupStamp) != stamp {
		return backupName{}, false
	}
	b := backupName{name: name, stamp: stamp}
	if suffix == "" {
		return b, true
	}
	digits, ok := strings.CutPrefix(suffix, "-")
	if !ok || digits == "" || digits[0] == '0' || strings.Trim(digits, "0123456789") != "" {
		return backupName{}, false
	}
	n, err := strconv.Atoi(digits)
	if err != nil || n > maxBackupSuffix {
		return backupName{}, false
	}
	b.n = n
	return b, true
}

// removeBackup deletes one pruned backup with unlinkFile, which never
// removes a directory. Tests replace it to make a removal fail.
var removeBackup = unlinkFile

// pruneBackups deletes the oldest of edict's backups of path, the resolved
// config file, until at most keep remain. The only candidates are regular
// files in path's own directory whose names parse exactly as Backup's
// names for path: never a symlink (it is neither followed nor removed), a
// directory, another config file's backups, or anything else. current is
// the base name of the backup this edit just made, or empty; it is always
// kept, even when a clock set back gives it an older stamp than the rest.
// Backups stamped after now were made while the clock was set ahead; they
// go first, so a stamp from the future cannot hold its copy of the file
// forever. Every candidate is tried and the errors are joined.
func pruneBackups(path string, keep int, current string, now time.Time) error {
	dir, base := filepath.Dir(path), filepath.Base(path)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("list backups of %s: %w", path, err)
	}
	var found []backupName
	for _, e := range entries {
		b, ok := parseBackupName(base, e.Name())
		if !ok || !e.Type().IsRegular() {
			continue
		}
		if current != "" && b.name == current {
			keep--
			continue
		}
		found = append(found, b)
	}
	keep = max(keep, 0)
	if len(found) <= keep {
		return nil
	}
	nowStamp := now.UTC().Format(backupStamp)
	slices.SortFunc(found, func(a, b backupName) int {
		return cmp.Or(
			// false sorts before true, so future stamps come first.
			compareBool(a.stamp <= nowStamp, b.stamp <= nowStamp),
			cmp.Compare(a.stamp, b.stamp),
			cmp.Compare(a.n, b.n),
		)
	})
	var errs []error
	for _, b := range found[:len(found)-keep] {
		full := filepath.Join(dir, b.name)
		// Look again just before removing: a name that has become a
		// symlink or anything but a regular file since the listing is
		// left alone.
		fi, err := os.Lstat(full)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if !fi.Mode().IsRegular() {
			continue
		}
		if err := removeBackup(full); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("remove old backups of %s: %w", path, err)
	}
	return nil
}

func compareBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case !a:
		return -1
	default:
		return 1
	}
}

// errChanged means the file changed between edict reading it and writing.
var errChanged = errors.New("another program changed the file while edict was editing it; nothing was written, run the command again")

// Replace writes newData to path atomically: a temporary file in the same
// directory, renamed over the original. Just before the rename it checks
// the file still holds what was read. That narrows the window in which a
// client rewriting the file loses its change to the moment between that
// check and the rename; it does not close it, since the clients take no
// lock edict could share. The backup holds the version edict read, and
// the help tells developers to restart the client after a change.
func Replace(path string, oldData []byte, existed bool, newData []byte, mode fs.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".edict-*")
	if err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	tmpName := tmp.Name()
	cleanup := func(err error) error {
		return errors.Join(fmt.Errorf("write %s: %w", path, err), os.Remove(tmpName))
	}
	if err := tmp.Chmod(mode); err != nil {
		return errors.Join(cleanup(err), tmp.Close())
	}
	if _, err := tmp.Write(newData); err != nil {
		return errors.Join(cleanup(err), tmp.Close())
	}
	if err := tmp.Sync(); err != nil {
		return errors.Join(cleanup(err), tmp.Close())
	}
	if err := tmp.Close(); err != nil {
		return cleanup(err)
	}
	if err := unchangedSince(path, oldData, existed); err != nil {
		return cleanup(err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return cleanup(err)
	}
	return nil
}

// removeFile deletes path if it still holds what was read, with the same
// check, and the same narrowed window, as Replace.
func removeFile(path string, oldData []byte) error {
	if err := unchangedSince(path, oldData, true); err != nil {
		return fmt.Errorf("remove %s: %w", path, err)
	}
	if err := os.Remove(path); err != nil {
		return fmt.Errorf("remove %s: %w", path, err)
	}
	return nil
}

// unchangedSince checks that path holds oldData, or is still missing when
// it was missing.
func unchangedSince(path string, oldData []byte, existed bool) error {
	current, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist) && !existed:
		return nil
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return err
	case !existed || err != nil || !bytes.Equal(current, oldData):
		return errChanged
	}
	return nil
}
