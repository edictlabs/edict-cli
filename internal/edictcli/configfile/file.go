// Package configfile edits the JSON config files of developers' coding
// agents and MCP clients for the edict CLI: the MCP setup helper
// and the hook installer both write through it.
//
// Every edit preserves every byte it does not need to change, is verified
// by the caller before anything is written, is shown as a diff with other
// entries' string values redacted, backs the file up first, and is atomic
// (a temporary file renamed into place). Nothing is written on a dry run.
package configfile

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// MaxBytes bounds the config files edict reads. Claude Code's
// ~/.claude.json grows with project history, so the bound is generous.
const MaxBytes = 64 << 20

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
	if remove {
		if err := removeFile(target, data); err != nil {
			return Result{}, err
		}
		return res, nil
	}
	if !existed {
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return Result{}, fmt.Errorf("create %s: %w", filepath.Dir(target), err)
		}
	} else {
		now := time.Now
		if c.Now != nil {
			now = c.Now
		}
		backup, err := Backup(target, data, mode, now())
		if err != nil {
			return Result{}, err
		}
		res.Backup = backup
	}
	if err := Replace(target, data, existed, next, mode); err != nil {
		return Result{}, err
	}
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
	base := path + ".edict-backup-" + now.UTC().Format("20060102T150405Z")
	for i := 0; i < 100; i++ {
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
