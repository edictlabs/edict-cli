package edictcli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/edictlabs/edict-cli/internal/edictcli/configfile"
)

// unlistableDir makes dir writable and searchable but not readable, so a
// config file in it can be read, backed up and replaced while listing the
// directory, which pruning needs, fails.
func unlistableDir(t *testing.T, dir string) {
	t.Helper()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs POSIX permissions enforced for this user")
	}
	if err := os.Chmod(dir, 0o300); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Error(err)
		}
	})
}

// TestPruneFailureWarnsAndSucceeds: when old backups cannot be pruned,
// mcp install and hook install still write the change and exit 0, and say
// so on stderr as a warning.
func TestPruneFailureWarnsAndSucceeds(t *testing.T) {
	cases := []struct {
		name string
		args []string
		file func(home string) string
	}{
		{"mcp", []string{"mcp", "install", "--client", "cursor"}, func(h string) string { return filepath.Join(h, ".cursor", "mcp.json") }},
		{"hook", []string{"hook", "install", "--client", "claude-code"}, func(h string) string { return filepath.Join(h, ".claude", "settings.json") }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			home, _ := isolateHooks(t)
			path := c.file(home)
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("{\n  \"theme\": \"dark\"\n}\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			unlistableDir(t, filepath.Dir(path))

			code, _, errOut := runCLI(c.args, "")
			if code != 0 {
				t.Fatalf("exit %d, stderr %q", code, errOut)
			}
			want := "edict " + c.name + " install: warning: "
			if !strings.Contains(errOut, want) || !strings.Contains(errOut, "could not all be removed") {
				t.Errorf("stderr lacks the prune warning: %q", errOut)
			}
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(got), "edict") {
				t.Errorf("change not written: %s", got)
			}
		})
	}
}

// TestHelpStatesBackupBoundAndReplacement: both installers' help says how
// many backups are kept and that re-running install replaces the whole
// edict entry, and no longer calls a re-run safe.
func TestHelpStatesBackupBoundAndReplacement(t *testing.T) {
	keep := fmt.Sprintf("keep only the %d newest of those backups", configfile.MaxBackups)
	for _, cmd := range []string{"mcp", "hook"} {
		_, out, _ := runCLI([]string{cmd, "--help"}, "")
		flat := strings.Join(strings.Fields(out), " ")
		if !strings.Contains(flat, keep) {
			t.Errorf("%s help does not state the backup bound %q", cmd, keep)
		}
		if !strings.Contains(flat, "Running install again replaces the whole edict") || !strings.Contains(flat, "by hand") || !strings.Contains(flat, "are not kept") {
			t.Errorf("%s help does not say a re-run replaces the entry and drops hand edits:\n%s", cmd, out)
		}
		if strings.Contains(flat, "again is safe") || strings.Contains(flat, "%!") {
			t.Errorf("%s help still calls a re-run safe or is misformatted:\n%s", cmd, out)
		}
	}
}

func TestBackupWarningNamesClientBoundAndError(t *testing.T) {
	got := backupWarning("edict mcp install", "Cursor", errors.New("remove old backups of /x: boom"))
	for _, want := range []string{"edict mcp install: warning: Cursor:", "the change was written", fmt.Sprintf("more than %d", configfile.MaxBackups), "boom"} {
		if !strings.Contains(got, want) {
			t.Errorf("warning %q lacks %q", got, want)
		}
	}
}
