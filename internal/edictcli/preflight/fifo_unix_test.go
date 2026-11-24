//go:build unix

package preflight

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"syscall"
	"testing"
	"time"
)

// TestCredentialsFIFONeverOpened makes ~/.aws/credentials and
// ~/.aws/config named pipes. Opening a pipe for reading blocks until a
// writer appears, so a preflight that opened either file would hang and
// fail this test; one that only stats them returns at once.
func TestCredentialsFIFONeverOpened(t *testing.T) {
	dir := t.TempDir()
	aws := filepath.Join(dir, ".aws")
	if err := os.Mkdir(aws, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"credentials", "config"} {
		if err := syscall.Mkfifo(filepath.Join(aws, name), 0o600); err != nil {
			t.Fatalf("mkfifo: %v", err)
		}
	}
	done := make(chan Report, 1)
	go func() {
		done <- Check(context.Background(), Options{Env: fakeEnv{}, Home: dir, Metadata: fakeProbe{}})
	}()
	select {
	case r := <-done:
		if got := names(r.Found); !reflect.DeepEqual(got, []string{"~/.aws/credentials", "~/.aws/config"}) {
			t.Fatalf("found = %v", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("preflight blocked on a credentials pipe: it opened a credential file")
	}
}
