// Package credstore keeps one secret per account in the operating system's
// credential store: the macOS Keychain through /usr/bin/security and the
// Secret Service on Linux through secret-tool. Other systems, Windows
// included, have no supported store yet, and sign-in stops there. Secrets
// go to the store on standard input, never on a command line, and are
// never written to a file.
package credstore

import (
	"errors"
	"strings"
)

// Service names edict's items in the store.
const Service = "Edict CLI"

// MaxSecret is the largest secret edict stores, the limit of the smallest
// store it may support, so a sign-in that fits one system fits them all.
const MaxSecret = 5 * 512

var (
	// ErrNotFound means the store has no item for the account.
	ErrNotFound = errors.New("no saved Edict sign-in")
	// ErrUnavailable means the store could not be used.
	ErrUnavailable = errors.New("the system credential store is not available")
)

// printable keeps a store's message to printable ASCII on one line.
func printable(s string) string {
	var b strings.Builder
	for _, r := range s {
		if b.Len() >= 200 {
			b.WriteString("...")
			break
		}
		if r >= 0x20 && r < 0x7f {
			b.WriteRune(r)
		}
	}
	return b.String()
}
