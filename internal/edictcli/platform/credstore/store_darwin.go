package credstore

import (
	"encoding/base64"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// Name is the store, for messages.
const Name = "the macOS Keychain"

// security is macOS's own command for the Keychain.
const security = "/usr/bin/security"

// errItemNotFound is the exit status security uses for a missing item.
const errItemNotFound = 44

// Set writes the item through security's interactive mode, which reads the
// command from standard input, so the secret never appears in a process
// list. The secret is stored base64-encoded, so no character in it needs
// quoting there.
//
// An item written by /usr/bin/security lists that program as trusted, so
// any process running as the same user can read it with security without a
// prompt. That is the same exposure the user's other command-line tools'
// tokens have; a prompt on every read would stop agents from working.
func Set(account string, secret []byte) error {
	line, err := addCommand(account, secret)
	if err != nil {
		return err
	}
	cmd := exec.Command(security, "-i")
	cmd.Stdin = strings.NewReader(line)
	out, err := cmd.CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "" {
		return fmt.Errorf("%w: the macOS Keychain refused the item: %s", ErrUnavailable, printable(string(out)))
	}
	return nil
}

// Get reads the item.
func Get(account string) ([]byte, error) {
	out, err := exec.Command(security, "find-generic-password", "-s", Service, "-a", account, "-w").Output()
	if exitCode(err) == errItemNotFound {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("%w: could not read the macOS Keychain: %v", ErrUnavailable, err)
	}
	secret, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(out)))
	if err != nil {
		return nil, fmt.Errorf("%w: the macOS Keychain item is damaged", ErrUnavailable)
	}
	return secret, nil
}

// Delete removes the item.
func Delete(account string) error {
	err := exec.Command(security, "delete-generic-password", "-s", Service, "-a", account).Run()
	if exitCode(err) == errItemNotFound {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("%w: could not delete the macOS Keychain item: %v", ErrUnavailable, err)
	}
	return nil
}

// addCommand is the add-generic-password line security -i reads. It
// refuses an account that could break out of its quotes.
func addCommand(account string, secret []byte) (string, error) {
	if !plainArg(account) {
		return "", errors.New("refusing to store an account name with quotes or control characters")
	}
	enc := base64.StdEncoding.EncodeToString(secret)
	return fmt.Sprintf("add-generic-password -U -s \"%s\" -a \"%s\" -l \"%s\" -w \"%s\"\n",
		Service, account, Service, enc), nil
}

// plainArg reports whether s is printable ASCII without quotes or
// backslashes, so it can be quoted for a command read from stdin.
func plainArg(s string) bool {
	for _, r := range s {
		if r < 0x20 || r >= 0x7f || r == '"' || r == '\\' {
			return false
		}
	}
	return s != ""
}

// exitCode returns the exit status of a finished command, or -1.
func exitCode(err error) int {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	return -1
}
