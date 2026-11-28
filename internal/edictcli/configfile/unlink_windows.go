//go:build windows

package configfile

import (
	"io/fs"
	"syscall"
)

// unlinkFile removes a file and never a directory: unlike os.Remove it
// does not fall back to RemoveDirectory, so a backup name swapped for an
// empty directory after pruning checked it is left alone.
func unlinkFile(name string) error {
	p, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return &fs.PathError{Op: "unlink", Path: name, Err: err}
	}
	if err := syscall.DeleteFile(p); err != nil {
		return &fs.PathError{Op: "unlink", Path: name, Err: err}
	}
	return nil
}
