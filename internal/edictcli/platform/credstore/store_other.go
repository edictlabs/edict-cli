//go:build !darwin && !linux

package credstore

import "fmt"

// Name is the store, for messages.
const Name = "none: edict keeps its sign-in only on macOS and Linux for now"

// errUnsupported says plainly why nothing can be stored here.
var errUnsupported = fmt.Errorf("%w: edict keeps its sign-in only in the macOS Keychain or the Linux Secret Service for now", ErrUnavailable)

// Get fails: this system has no store edict supports.
func Get(string) ([]byte, error) { return nil, errUnsupported }

// Set fails; see Get.
func Set(string, []byte) error { return errUnsupported }

// Delete fails; see Get.
func Delete(string) error { return errUnsupported }
