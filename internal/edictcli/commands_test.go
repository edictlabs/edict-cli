package edictcli

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// isolate points HOME and the config directories at a temp dir and
// clears the variables preflight looks at, so tests do not see the
// machine they run on.
func isolate(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("APPDATA", filepath.Join(home, "AppData"))
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	useMemStore(t)
	t.Setenv("EDICT_URL", "")
	// Tests run inside coding agents too; start from a person's shell.
	for _, name := range append([]string{"EDICT_AGENT", "EDICT_INTERACTIVE"}, agentMarkers...) {
		t.Setenv(name, "")
	}
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(name, "AWS_") || strings.HasPrefix(name, "TF_TOKEN_") || strings.HasPrefix(name, "CI_JOB_") ||
			strings.HasPrefix(name, "CIRCLE_OIDC") || name == "GITHUB_TOKEN" || name == "GH_TOKEN" || name == "TFE_TOKEN" ||
			name == "ACTIONS_ID_TOKEN_REQUEST_TOKEN" || name == "BITBUCKET_STEP_OIDC_TOKEN" || name == "SYSTEM_ACCESSTOKEN" ||
			name == "GOOGLE_APPLICATION_CREDENTIALS" || name == "AZURE_CLIENT_SECRET" || name == "ARM_CLIENT_SECRET" || name == "KUBECONFIG" {
			t.Setenv(name, "")
		}
	}
	return home
}

func TestPreflightCommand(t *testing.T) {
	home := isolate(t)

	code, out, errOut := runCLI([]string{"preflight", "--no-metadata"}, "")
	if code != 0 || errOut != "" {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	if !strings.HasPrefix(out, "edict preflight: incomplete\n") || !strings.Contains(out, "skipped with --no-metadata") {
		t.Errorf("clean machine output:\n%s", out)
	}

	if err := os.MkdirAll(filepath.Join(home, ".aws"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".aws", "credentials"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AWS_SESSION_TOKEN", "secret-session-value")
	code, out, errOut = runCLI([]string{"preflight", "--json", "--no-metadata"}, "")
	if code != 0 || errOut != "" {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	var doc struct {
		Result      string `json:"result"`
		Explanation string `json:"explanation"`
		Found       []struct {
			Source, Name string
		} `json:"found"`
		Unchecked []any `json:"unchecked"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out)
	}
	if doc.Result != "governed_path" || !strings.Contains(doc.Explanation, "act around it") || len(doc.Found) != 2 || doc.Unchecked == nil {
		t.Errorf("json = %s", out)
	}
	if strings.Contains(out, "secret") {
		t.Error("a value reached the output")
	}
}

func TestPreflightUsage(t *testing.T) {
	cases := []struct {
		args       []string
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{[]string{"preflight", "--help"}, 0, "none found", ""},
		{[]string{"preflight", "-h"}, 0, "--identity", ""},
		{[]string{"preflight", "--nope"}, 1, "", "flag provided but not defined"},
		{[]string{"preflight", "extra"}, 1, "", "unexpected argument"},
	}
	for _, tc := range cases {
		code, out, errOut := runCLI(tc.args, "")
		if code != tc.wantCode || !strings.Contains(out, tc.wantStdout) || !strings.Contains(errOut, tc.wantStderr) {
			t.Errorf("%v: exit %d, stdout %q, stderr %q", tc.args, code, out, errOut)
		}
	}
}

// recordBrowser replaces the browser opener for one test: it records each
// URL and answers err, and never opens a browser.
func recordBrowser(t *testing.T, err error) *[]string {
	t.Helper()
	var opened []string
	saved := openBrowser
	openBrowser = func(url string) error {
		opened = append(opened, url)
		return err
	}
	t.Cleanup(func() { openBrowser = saved })
	return &opened
}

// reportLink returns the confirm page link edict preflight --report
// printed, and the payload its fragment carries.
func reportLink(t *testing.T, out, origin string) (string, string) {
	t.Helper()
	prefix := origin + "/lane/preflight/report#r="
	for _, line := range strings.Split(out, "\n") {
		if enc, ok := strings.CutPrefix(line, prefix); ok {
			raw, err := base64.RawURLEncoding.DecodeString(enc)
			if err != nil {
				t.Fatalf("fragment is not base64url: %v", err)
			}
			return line, string(raw)
		}
	}
	t.Fatalf("no %s link in output:\n%s", prefix, out)
	return "", ""
}

func TestPreflightReportOpensTheConfirmPage(t *testing.T) {
	home := isolate(t)
	if err := os.MkdirAll(filepath.Join(home, ".aws"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".aws", "credentials"), []byte("secret-file-content"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AWS_SESSION_TOKEN", "secret-session-value")
	t.Setenv("TF_TOKEN_tfe.corp.example.test", "secret-tf-value")
	opened := recordBrowser(t, nil)

	code, out, errOut := runCLI([]string{"preflight", "--no-metadata", "--report", "--url", "http://localhost:3000"}, "")
	if code != 0 || errOut != "" {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	if !strings.HasPrefix(out, "edict preflight: governed path\n") {
		t.Errorf("the usual report is not printed first:\n%s", out)
	}
	link, payload := reportLink(t, out, "http://localhost:3000")
	if len(*opened) != 1 || (*opened)[0] != link {
		t.Errorf("opened %q, want the printed link once", *opened)
	}
	want := `{"result":"governed_path","found":[{"source":"environment","name":"AWS_SESSION_TOKEN"},` +
		`{"source":"environment","name":"TF_TOKEN_*"},{"source":"file","name":"~/.aws/credentials"}],` +
		`"unchecked":[{"source":"metadata","name":"EC2 instance role"}],"cli_version":"` + ReleaseVersion + `"}`
	if payload != want {
		t.Errorf("payload\n got %s\nwant %s", payload, want)
	}
	for _, s := range []string{"nothing has been sent", "Nothing is sent until you press Send to Edict", `"TF_TOKEN_*"`, "Opened the page in your browser."} {
		if !strings.Contains(out, s) {
			t.Errorf("output lacks %q:\n%s", s, out)
		}
	}
	// The local text report names the variable in full, as it always has;
	// what is shared (the printed payload and the link) carries no host.
	_, shared, ok := strings.Cut(out, "\nReport for Edict.")
	if !ok {
		t.Fatalf("no shared report section:\n%s", out)
	}
	for _, s := range []string{"secret", home, "corp.example.test"} {
		if strings.Contains(shared, s) || strings.Contains(payload, s) {
			t.Errorf("%q reached the shared report or the link", s)
		}
	}
	if strings.Contains(out, "secret") || strings.Contains(out, home) {
		t.Error("a value or the home directory reached the output")
	}
}

func TestPreflightReportOrigin(t *testing.T) {
	isolate(t)
	recordBrowser(t, nil)
	t.Setenv("EDICT_URL", "https://edict.example.com")
	_, out, _ := runCLI([]string{"preflight", "--no-metadata", "--report"}, "")
	reportLink(t, out, "https://edict.example.com")
	_, out, _ = runCLI([]string{"preflight", "--no-metadata", "--report", "--url", "http://127.0.0.1:3000/"}, "")
	reportLink(t, out, "http://127.0.0.1:3000")
	t.Setenv("EDICT_URL", "")
	_, out, _ = runCLI([]string{"preflight", "--no-metadata", "--report"}, "")
	reportLink(t, out, "https://platform.edictlabs.ai")
}

func TestPreflightReportWithoutABrowserPrintsTheLink(t *testing.T) {
	isolate(t)
	for _, tc := range []struct {
		err  error
		want string
	}{
		{errNoBrowser, "No browser to open here: open the link above"},
		{errors.New("exec: open: not found"), "Could not open a browser (exec: open: not found): open the link above"},
	} {
		recordBrowser(t, tc.err)
		code, out, errOut := runCLI([]string{"preflight", "--no-metadata", "--report", "--url", "http://localhost:3000"}, "")
		if code != 0 || errOut != "" || !strings.Contains(out, tc.want) {
			t.Errorf("exit %d, stderr %q, stdout:\n%s", code, errOut, out)
		}
		reportLink(t, out, "http://localhost:3000")
	}
}

func TestPreflightReportSharesIdentityOnlyWithIdentity(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake aws CLI is a POSIX shell script")
	}
	isolate(t)
	// A fake aws CLI first on PATH answers get-caller-identity.
	bin := t.TempDir()
	script := "#!/bin/sh\necho '{\"UserId\":\"AIDASECRETUSERID\",\"Account\":\"123456789012\",\"Arn\":\"arn:aws:iam::123456789012:user/dev\"}'\n"
	if err := os.WriteFile(filepath.Join(bin, "aws"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	recordBrowser(t, nil)
	_, out, _ := runCLI([]string{"preflight", "--no-metadata", "--identity", "--report", "--url", "http://localhost:3000"}, "")
	_, payload := reportLink(t, out, "http://localhost:3000")
	if !strings.Contains(payload, `"identity":{"account":"123456789012","arn":"arn:aws:iam::123456789012:user/dev"}`) || strings.Contains(payload, "AIDASECRETUSERID") {
		t.Errorf("payload with --identity = %s", payload)
	}
	_, out, _ = runCLI([]string{"preflight", "--no-metadata", "--report", "--url", "http://localhost:3000"}, "")
	if _, payload = reportLink(t, out, "http://localhost:3000"); strings.Contains(payload, `"identity"`) {
		t.Errorf("payload without --identity = %s", payload)
	}
}

func TestPreflightWithoutReportOpensNothing(t *testing.T) {
	isolate(t)
	opened := recordBrowser(t, nil)
	for _, args := range [][]string{{"preflight", "--no-metadata"}, {"preflight", "--no-metadata", "--json"}} {
		code, out, errOut := runCLI(args, "")
		if code != 0 || errOut != "" || strings.Contains(out, "/lane/preflight/report") || strings.Contains(out, "Send to Edict") {
			t.Errorf("%v: exit %d, stderr %q, stdout:\n%s", args, code, errOut, out)
		}
	}
	if len(*opened) != 0 {
		t.Errorf("opened %q without --report", *opened)
	}
}

func TestPreflightReportUsage(t *testing.T) {
	isolate(t)
	opened := recordBrowser(t, nil)
	cases := []struct {
		args       []string
		wantStderr string
	}{
		{[]string{"preflight", "--url", "http://localhost:3000"}, "--url is used only with --report"},
		{[]string{"preflight", "--url", ""}, "--url is used only with --report"},
		{[]string{"preflight", "--report", "--json"}, "cannot be used together"},
		{[]string{"preflight", "--report", "--url", "http://edict.example.com"}, "must use https"},
		{[]string{"preflight", "--report", "--url", "https://u:p@edict.example.com"}, "user name or password"},
		{[]string{"preflight", "--report", "--url", "https://edict.example.com/lane"}, "no path"},
	}
	for _, tc := range cases {
		code, out, errOut := runCLI(tc.args, "")
		if code != 1 || out != "" || !strings.Contains(errOut, tc.wantStderr) {
			t.Errorf("%v: exit %d, stdout %q, stderr %q", tc.args, code, out, errOut)
		}
	}
	t.Setenv("EDICT_URL", "ftp://edict.example.com")
	if code, _, errOut := runCLI([]string{"preflight", "--report"}, ""); code != 1 || !strings.Contains(errOut, "must use https") {
		t.Errorf("bad $EDICT_URL: exit %d, stderr %q", code, errOut)
	}
	if len(*opened) != 0 {
		t.Errorf("opened %q on a usage error", *opened)
	}
}

func TestPreflightReportWriteFailureIsReported(t *testing.T) {
	isolate(t)
	opened := recordBrowser(t, nil)
	var errOut strings.Builder
	code := Run([]string{"preflight", "--no-metadata", "--report", "--url", "http://localhost:3000"}, strings.NewReader(""), failingWriter{}, &errOut)
	if code != 1 || !strings.Contains(errOut.String(), "could not write") {
		t.Errorf("exit %d, stderr %q", code, errOut.String())
	}
	if len(*opened) != 0 {
		t.Errorf("opened %q though nothing was printed", *opened)
	}
}

func TestMCPCommand(t *testing.T) {
	home := isolate(t)
	if err := os.MkdirAll(filepath.Join(home, ".cursor"), 0o700); err != nil {
		t.Fatal(err)
	}
	cursor := filepath.Join(home, ".cursor", "mcp.json")

	code, out, errOut := runCLI([]string{"mcp", "install", "--dry-run"}, "")
	if code != 0 || errOut != "" || !strings.Contains(out, "Cursor: would add") || !strings.Contains(out, "+      \"url\": \"https://platform.edictlabs.ai/api/v1/mcp\"") {
		t.Fatalf("dry run: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if _, err := os.Stat(cursor); !os.IsNotExist(err) {
		t.Fatal("dry run wrote the file")
	}

	t.Setenv("EDICT_URL", "http://localhost:8080")
	code, out, errOut = runCLI([]string{"mcp", "install", "--client", "cursor"}, "")
	if code != 0 || errOut != "" || !strings.Contains(out, "Cursor: added") || !strings.Contains(out, "signs you in") {
		t.Fatalf("install: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	b, err := os.ReadFile(cursor)
	if err != nil || !strings.Contains(string(b), "http://localhost:8080/api/v1/mcp") {
		t.Fatalf("cursor config = %q, %v", b, err)
	}

	code, out, _ = runCLI([]string{"mcp", "install", "--client", "cursor", "--url", "http://localhost:8080"}, "")
	if code != 0 || !strings.Contains(out, "already has the edict entry") {
		t.Errorf("second install: exit %d, stdout %q", code, out)
	}

	code, out, _ = runCLI([]string{"mcp", "uninstall", "--client", "cursor"}, "")
	if code != 0 || !strings.Contains(out, "Cursor: removed") {
		t.Errorf("uninstall: exit %d, stdout %q", code, out)
	}
	b, err = os.ReadFile(cursor)
	if err != nil || strings.Contains(string(b), "edict") {
		t.Errorf("after uninstall = %q, %v", b, err)
	}

	// A refused file makes the command fail.
	if err := os.WriteFile(cursor, []byte("{ // comment\n}"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, _ = runCLI([]string{"mcp", "install", "--client", "cursor"}, "")
	if code != 1 || !strings.Contains(out, "Cursor: failed") {
		t.Errorf("refused file: exit %d, stdout %q", code, out)
	}
}

func TestMCPResultWriteFailureIsReported(t *testing.T) {
	home := isolate(t)
	if err := os.MkdirAll(filepath.Join(home, ".cursor"), 0o700); err != nil {
		t.Fatal(err)
	}
	var errOut strings.Builder
	code := Run([]string{"mcp", "install", "--dry-run"}, strings.NewReader(""), failingWriter{}, &errOut)
	if code != 1 || !strings.Contains(errOut.String(), "could not write the result") {
		t.Fatalf("exit %d, stderr %q", code, errOut.String())
	}
}

func TestPreflightResultWriteFailureIsReported(t *testing.T) {
	isolate(t)
	for _, args := range [][]string{{"preflight", "--no-metadata"}, {"preflight", "--no-metadata", "--json"}} {
		var errOut strings.Builder
		code := Run(args, strings.NewReader(""), failingWriter{}, &errOut)
		if code != 1 || !strings.Contains(errOut.String(), "could not write the result") {
			t.Errorf("%v: exit %d, stderr %q", args, code, errOut.String())
		}
	}
}

func TestMCPUsage(t *testing.T) {
	isolate(t)
	cases := []struct {
		args       []string
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{[]string{"mcp"}, 1, "", "edict mcp install"},
		{[]string{"mcp", "--help"}, 0, "~/.cursor/mcp.json", ""},
		{[]string{"mcp", "install", "-h"}, 0, "No token is written", ""},
		{[]string{"mcp", "list"}, 1, "", `unknown command "list"`},
		{[]string{"mcp", "install", "--url", "http://edict.example.com"}, 1, "", "must use https"},
		{[]string{"mcp", "install", "--client", "emacs"}, 1, "", "unknown client"},
		{[]string{"mcp", "install"}, 1, "", "no supported MCP client found"},
		{[]string{"mcp", "uninstall", "--url", "https://x"}, 1, "", "flag provided but not defined"},
		{[]string{"mcp", "install", "extra"}, 1, "", "unexpected argument"},
	}
	for _, tc := range cases {
		code, out, errOut := runCLI(tc.args, "")
		if code != tc.wantCode || !strings.Contains(out, tc.wantStdout) || !strings.Contains(errOut, tc.wantStderr) {
			t.Errorf("%v: exit %d, stdout %q, stderr %q", tc.args, code, out, errOut)
		}
	}
}
