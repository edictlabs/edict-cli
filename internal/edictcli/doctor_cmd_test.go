package edictcli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/edictlabs/edict-cli/internal/edictcli/auth"
	"github.com/edictlabs/edict-cli/internal/edictcli/mcpsetup"
)

type doctorJSON struct {
	Version string `json:"version"`
	Checks  []struct {
		ID, Status, Detail, Fix string
	} `json:"checks"`
}

func runDoctorJSON(t *testing.T, args ...string) (int, doctorJSON) {
	t.Helper()
	code, out, errOut := runCLI(append([]string{"doctor", "--json", "--no-metadata"}, args...), "")
	var d doctorJSON
	if err := json.Unmarshal([]byte(out), &d); err != nil {
		t.Fatalf("not JSON (stderr %q): %v\n%s", errOut, err, out)
	}
	return code, d
}

func statusOf(d doctorJSON, id string) string {
	for _, c := range d.Checks {
		if c.ID == id {
			return c.Status
		}
	}
	return ""
}

func fixOf(d doctorJSON, id string) string {
	for _, c := range d.Checks {
		if c.ID == id {
			return c.Fix
		}
	}
	return ""
}

// edictOnPath puts a stand-in edict on PATH, so the PATH check passes.
func edictOnPath(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in edict is a shell script")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "edict"), []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
}

func TestDoctorReportsProblemsWithTheirFix(t *testing.T) {
	home, _ := isolateHooks(t)
	for _, dir := range []string{".claude", ".cursor", ".aws"} {
		if err := os.MkdirAll(filepath.Join(home, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	credentials := filepath.Join(home, ".aws", "credentials")
	if err := os.WriteFile(credentials, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	code, d := runDoctorJSON(t)
	if code != 1 || d.Version == "" || statusOf(d, "version") != "ok" {
		t.Fatalf("exit %d, report %+v", code, d)
	}
	for id, fix := range map[string]string{
		"mcp.claude-code":  "edict connect --client claude-code",
		"mcp.cursor":       "edict connect --client cursor",
		"hook.claude-code": "edict connect --client claude-code",
		"hook.cursor":      "edict connect --client cursor",
		"preflight":        "edict preflight",
	} {
		if statusOf(d, id) != "problem" || fixOf(d, id) != fix {
			t.Errorf("%s = %q, fix %q; want problem, %q", id, statusOf(d, id), fixOf(d, id), fix)
		}
	}
	// doctor only reads: nothing was written, the credentials are untouched.
	if _, err := os.Stat(filepath.Join(home, ".claude.json")); !os.IsNotExist(err) {
		t.Error("doctor wrote an agent's config")
	}
	if _, err := os.Stat(credentials); err != nil {
		t.Errorf("credentials file touched: %v", err)
	}

	code, out, _ := runCLI([]string{"doctor", "--no-metadata"}, "")
	if code != 1 || !strings.Contains(out, "fix: edict connect --client cursor") {
		t.Errorf("text: exit %d\n%s", code, out)
	}
}

func TestDoctorHealthyMachineExitsZero(t *testing.T) {
	home, _ := isolateHooks(t)
	if err := os.MkdirAll(filepath.Join(home, ".cursor"), 0o700); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := runCLI([]string{"connect"}, ""); code != 0 {
		t.Fatalf("connect exit %d", code)
	}
	edictOnPath(t)
	// Signed in, with a sign-in that is still usable.
	if err := auth.Save(credentials, auth.Record{Origin: mcpsetup.DefaultBaseURL, ClientID: "c", AccessToken: "a",
		AccessExpires: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	code, out, _ := runCLI([]string{"doctor", "--no-metadata"}, "")
	if code != 0 || !strings.Contains(out, "[ok]      Cursor: Edict MCP server registered") ||
		!strings.Contains(out, "[ok]      Cursor: edict hook installed") || !strings.Contains(out, "Nothing to fix.") {
		t.Fatalf("exit %d, stdout:\n%s", code, out)
	}
	// The metadata check skipped on request is a fact, not a failure.
	_, d := runDoctorJSON(t)
	if statusOf(d, "preflight") != "info" {
		t.Errorf("preflight = %q", statusOf(d, "preflight"))
	}
}

// An entry that points at another Edict, or a hook changed by hand, is
// reported with the command to replace it; doctor never replaces it.
func TestDoctorReportsDifferingEntries(t *testing.T) {
	home, _ := isolateHooks(t)
	if err := os.MkdirAll(filepath.Join(home, ".cursor"), 0o700); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := runCLI([]string{"connect", "--url", "http://localhost:9"}, ""); code != 0 {
		t.Fatal("connect failed")
	}
	before, err := os.ReadFile(filepath.Join(home, ".cursor", "mcp.json"))
	if err != nil {
		t.Fatal(err)
	}
	code, d := runDoctorJSON(t)
	if code != 1 || statusOf(d, "mcp.cursor") != "problem" ||
		fixOf(d, "mcp.cursor") != "edict mcp install --client cursor --url https://platform.edictlabs.ai" {
		t.Fatalf("stale url: exit %d, %+v", code, d)
	}
	after, err := os.ReadFile(filepath.Join(home, ".cursor", "mcp.json"))
	if err != nil || string(after) != string(before) {
		t.Fatalf("doctor changed the entry: %v", err)
	}
	if _, d = runDoctorJSON(t, "--url", "http://localhost:9"); statusOf(d, "mcp.cursor") != "ok" {
		t.Fatalf("matching url: %+v", d)
	}
}

func TestDoctorUsage(t *testing.T) {
	isolateHooks(t)
	cases := []struct {
		args       []string
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{[]string{"doctor", "extra"}, 1, "", "unexpected argument"},
		{[]string{"doctor", "--url", "http://example.com"}, 1, "", "must use https"},
		{[]string{"doctor", "--fix"}, 1, "", "flag provided but not defined"},
		{[]string{"doctor", "--help"}, 0, "doctor only reads", ""},
		{[]string{"doctor", "--no-metadata"}, 1, "fix: edict login", ""},
	}
	for _, tc := range cases {
		code, out, errOut := runCLI(tc.args, "")
		if code != tc.wantCode || !strings.Contains(out, tc.wantStdout) || !strings.Contains(errOut, tc.wantStderr) {
			t.Errorf("%v: exit %d, stdout %q, stderr %q", tc.args, code, out, errOut)
		}
	}
}
