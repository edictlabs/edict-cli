package edictcli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/edictlabs/edict-cli/internal/edictcli/auth"
)

// unreadableStore cannot be read at all.
type unreadableStore struct{ memStore }

func (*unreadableStore) Get(string) ([]byte, error) {
	return nil, fmt.Errorf("%w: store locked\x1b[2J", auth.ErrUnavailable)
}

func useUnreadableStore(t *testing.T) {
	t.Helper()
	old := credentials
	credentials = &unreadableStore{memStore{items: map[string][]byte{}}}
	t.Cleanup(func() { credentials = old })
}

// connect reports a store it cannot read instead of claiming nobody is
// signed in, and exits 1.
func TestConnectReportsAnUnreadableStore(t *testing.T) {
	home, _ := isolateHooks(t)
	if err := os.MkdirAll(filepath.Join(home, ".cursor"), 0o700); err != nil {
		t.Fatal(err)
	}
	useUnreadableStore(t)
	for _, args := range [][]string{{"connect"}, {"connect", "--dry-run"}} {
		code, out, errOut := runCLI(args, "")
		if code != 1 || !strings.Contains(errOut, "could not read the sign-in: ") || !strings.Contains(errOut, "store locked") ||
			strings.Contains(errOut, "\x1b") || strings.Contains(out, "Not signed in") || strings.Contains(out, "Would sign in") {
			t.Errorf("%v: exit %d, stdout %q, stderr %q", args, code, out, errOut)
		}
	}
}

// doctor reports an unreadable store as unknown, with no fix to run.
func TestDoctorReportsAnUnreadableStore(t *testing.T) {
	isolateHooks(t)
	useUnreadableStore(t)
	code, d := runDoctorJSON(t)
	if code != 1 || statusOf(d, "signin") != "unknown" || fixOf(d, "signin") != "" {
		t.Fatalf("exit %d, signin %q, fix %q", code, statusOf(d, "signin"), fixOf(d, "signin"))
	}
}
