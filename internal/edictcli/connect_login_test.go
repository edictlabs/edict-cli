package edictcli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/edictlabs/edict-cli/internal/edictcli/auth"
)

func TestConnectSignsIn(t *testing.T) {
	home, _ := isolateHooks(t)
	if err := os.MkdirAll(filepath.Join(home, ".cursor"), 0o700); err != nil {
		t.Fatal(err)
	}
	opened := fakeBrowser(t)
	s, _ := fakeEdict(t)

	code, out, _ := runCLI([]string{"connect", "--dry-run", "--url", s.URL}, "")
	if code != 0 || !strings.Contains(out, "Would sign in to "+s.URL) || len(*opened) != 0 {
		t.Fatalf("dry run: exit %d, %q", code, out)
	}
	// Without a terminal, connect says how to sign in and opens nothing.
	code, out, _ = runCLI([]string{"connect", "--url", s.URL}, "")
	if code != 0 || !strings.Contains(out, "At a terminal, run: edict login --url "+s.URL) || len(*opened) != 0 {
		t.Fatalf("no terminal: exit %d, %q", code, out)
	}
	testTerminal = true
	t.Cleanup(func() { testTerminal = false })
	code, out, _ = runCLI([]string{"connect", "--url", s.URL}, "")
	if code != 0 || !strings.Contains(out, "edict CLI sign-in") || !strings.Contains(out, "Signed in to "+s.URL) || len(*opened) != 1 {
		t.Fatalf("connect: exit %d, %q", code, out)
	}
	code, out, _ = runCLI([]string{"connect", "--url", s.URL}, "")
	if code != 0 || !strings.Contains(out, "Already signed in to "+s.URL) || len(*opened) != 1 {
		t.Fatalf("second connect: exit %d, %q", code, out)
	}

	code, d := runDoctorJSON(t, "--url", s.URL)
	if statusOf(d, "signin") != "ok" {
		t.Fatalf("doctor after sign-in: exit %d, %+v", code, d)
	}
	useMemStore(t)
	_, d = runDoctorJSON(t, "--url", s.URL)
	if statusOf(d, "signin") != "problem" || fixOf(d, "signin") != "edict login --url "+s.URL {
		t.Errorf("signed out: %q, fix %q", statusOf(d, "signin"), fixOf(d, "signin"))
	}
}

// doctor only reads: an expired sign-in is reported with its fix and left
// in the store.
func TestDoctorSignInCheckNeverSignsOut(t *testing.T) {
	isolateHooks(t)
	kc := &memStore{items: map[string][]byte{}}
	credentials = kc
	expired := auth.Record{Origin: "https://platform.edictlabs.ai", ClientID: "c", AccessToken: "a",
		AccessExpires: time.Now().Add(-2 * time.Hour), RefreshToken: "r", RefreshExpires: time.Now().Add(-time.Hour)}
	if err := auth.Save(kc, expired); err != nil {
		t.Fatal(err)
	}
	_, d := runDoctorJSON(t)
	if statusOf(d, "signin") != "problem" || fixOf(d, "signin") != "edict login" {
		t.Fatalf("expired sign-in: %+v", d)
	}
	if len(kc.items) != 1 {
		t.Error("doctor removed the sign-in")
	}
}
