//go:build unix

package configfile

import (
	"io/fs"
	"syscall"
)

// unlinkFile removes a file and never a directory: unlike os.Remove it
// does not fall back to rmdir, so a backup name swapped for an empty
// directory after pruning checked it is left alone.
func unlinkFile(name string) error {
	if err := syscall.Unlink(name); err != nil {
		return &fs.PathError{Op: "unlink", Path: name, Err: err}
	}
	return nil
}
