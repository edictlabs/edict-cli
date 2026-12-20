package edictcli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/edictlabs/edict-cli/internal/edictcli/lane"
)

// With stdout a terminal but stdin not one, receipt prints the plain card
// and never starts the terminal views, which would read stdin.
func TestReceiptNeedsBothStreamsForTheFullView(t *testing.T) {
	isolate(t)
	f := newFakeLane(t)
	signedIn(t, f.URL)
	out, err := os.Create(filepath.Join(t.TempDir(), "tty"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = out.Close() }()
	old := terminalFd
	terminalFd = func(fd uintptr) bool { return fd == out.Fd() }
	t.Cleanup(func() { terminalFd = old })
	var errOut strings.Builder
	if code := Run([]string{"receipt", "rc-1", "--url", f.URL}, strings.NewReader(""), out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	got, err := os.ReadFile(out.Name())
	if err != nil {
		t.Fatal(err)
	}
	var r lane.Receipt
	if err := json.Unmarshal([]byte(`{"receipt":{"id":"rc-1","summary":"Scale api","outcome":"executed","exceptions":[]}}`), &r); err != nil {
		t.Fatal(err)
	}
	if want := lane.ReceiptCard(r, lane.Rounded); string(got) != want {
		t.Fatalf("got:\n%q\nwant the plain card:\n%q", got, want)
	}
}
