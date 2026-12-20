package credstore

import (
	"bytes"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// Name is the store, for messages.
const Name = "the Secret Service (through secret-tool)"

// secretTool is libsecret's command for the Secret Service (GNOME Keyring,
// KWallet and others).
const secretTool = "secret-tool"

// attrService is the attribute the item is found by, with the account.
const attrService = "edict-cli"

func secretToolPath() (string, error) {
	p, err := exec.LookPath(secretTool)
	if err != nil {
		return "", fmt.Errorf("%w: edict keeps its sign-in in the Secret Service through secret-tool; install it (Debian and Ubuntu: libsecret-tools, Fedora: libsecret)", ErrUnavailable)
	}
	return p, nil
}

// Set passes the secret on standard input, never on the command line.
func Set(account string, secret []byte) error {
	switch {
	case len(secret) == 0:
		return fmt.Errorf("%w: refusing to store an empty sign-in", ErrUnavailable)
	case len(secret) > MaxSecret:
		return fmt.Errorf("%w: the sign-in is %d bytes, more than edict stores", ErrUnavailable, len(secret))
	}
	p, err := secretToolPath()
	if err != nil {
		return err
	}
	cmd := exec.Command(p, "store", "--label", Service, "service", attrService, "account", account)
	cmd.Stdin = bytes.NewReader(secret)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%w: the Secret Service refused the item: %s", ErrUnavailable, printable(string(out)))
	}
	return nil
}

// Get reads the item. secret-tool exits 1 with nothing on stderr when there
// is no such item; any other failure, or an empty item, means the store
// could not be used.
func Get(account string) ([]byte, error) {
	p, err := secretToolPath()
	if err != nil {
		return nil, err
	}
	var stderr bytes.Buffer
	cmd := exec.Command(p, "lookup", "service", attrService, "account", account)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	code := -1
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		code = ee.ExitCode()
	}
	if cerr := lookupResult(err, code, stderr.String(), out); cerr != nil {
		return nil, cerr
	}
	return out, nil
}

// lookupResult classifies a secret-tool lookup: exit 1 with nothing on
// stderr is a missing item; any other failure, or an empty item, means the
// store could not be used.
func lookupResult(err error, code int, stderr string, out []byte) error {
	switch {
	case err != nil && code == 1 && strings.TrimSpace(stderr) == "":
		return ErrNotFound
	case err != nil:
		return fmt.Errorf("%w: could not read the Secret Service: %v %s", ErrUnavailable, err, printable(stderr))
	case len(out) == 0:
		return fmt.Errorf("%w: the Secret Service returned an empty item", ErrUnavailable)
	}
	return nil
}

// Delete removes the item. An item that exists but cannot be read (empty
// or damaged) is still removed.
func Delete(account string) error {
	if _, err := Get(account); errors.Is(err, ErrNotFound) {
		return err
	}
	p, err := secretToolPath()
	if err != nil {
		return err
	}
	if out, err := exec.Command(p, "clear", "service", attrService, "account", account).CombinedOutput(); err != nil {
		return fmt.Errorf("%w: could not delete the Secret Service item: %s", ErrUnavailable, printable(string(out)))
	}
	return nil
}
