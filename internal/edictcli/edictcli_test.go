package edictcli

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/edictlabs/edict-cli/internal/edictcli/hook"
)

func runCLI(args []string, stdin string) (int, string, string) {
	var out, errOut bytes.Buffer
	code := Run(args, strings.NewReader(stdin), &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestRun(t *testing.T) {
	cases := []struct {
		name       string
		args       []string
		stdin      string
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{"no args", nil, "", 1, "", "Usage:"},
		{"help", []string{"--help"}, "", 0, "hook ", ""},
		{"help lists preflight", []string{"--help"}, "", 0, "preflight     Check", ""},
		{"help lists mcp", []string{"--help"}, "", 0, "mcp           Add or remove", ""},
		{"-h", []string{"-h"}, "", 0, "hook ", ""},
		{"short version flag", []string{"-v"}, "", 0, "edict " + ReleaseVersion + " (", ""},
		{"version flag", []string{"--version"}, "", 0, "edict " + ReleaseVersion + " (", ""},
		{"version command", []string{"version"}, "", 0, "edict " + ReleaseVersion + " (", ""},
		{"unknown", []string{"deploy"}, "", 1, "", `unknown command "deploy"`},
		{"hook help", []string{"hook", "--help"}, "", 0, "onFailure", ""},
		{"hook help version note", []string{"hook", "--help"}, "", 0, "Claude Code v2.1.295 or later", ""},
		{"hook -h", []string{"hook", "-h"}, "", 0, hook.MCPToolRequestChange, ""},
		{"hook bad flag", []string{"hook", "--nope"}, "", 1, "", "flag provided but not defined"},
		{"hook extra arg", []string{"hook", "extra"}, "", 1, "", "unexpected argument"},
		{"hook deny", []string{"hook"}, `{"tool_name":"Bash","tool_input":{"command":"sudo /usr/local/bin/aws s3 rb s3://b"}}`, 0, `"permissionDecision":"deny"`, ""},
		{"hook allow", []string{"hook"}, `{"tool_name":"Bash","tool_input":{"command":"echo aws"}}`, 0, "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, out, errOut := runCLI(tc.args, tc.stdin)
			if code != tc.wantCode {
				t.Fatalf("exit = %d, want %d (stderr %q)", code, tc.wantCode, errOut)
			}
			if tc.wantStdout == "" && out != "" {
				t.Fatalf("stdout = %q, want empty", out)
			}
			if !strings.Contains(out, tc.wantStdout) {
				t.Fatalf("stdout = %q, want it to contain %q", out, tc.wantStdout)
			}
			if tc.wantStderr == "" && errOut != "" {
				t.Fatalf("stderr = %q, want empty", errOut)
			}
			if !strings.Contains(errOut, tc.wantStderr) {
				t.Fatalf("stderr = %q, want it to contain %q", errOut, tc.wantStderr)
			}
		})
	}
}

func TestHookHelpListsEverySteeredTool(t *testing.T) {
	_, out, _ := runCLI([]string{"hook", "--help"}, "")
	want := "Steered tools: aws, aws-vault, az, cdk, eksctl, gcloud, helm, kubectl, pulumi, terraform, terragrunt, tofu.\n"
	if !strings.Contains(out, want) {
		t.Errorf("hook help does not list the steered tools exactly; want line %q in:\n%s", want, out)
	}
	if !strings.Contains(out, "not a security boundary") {
		t.Error("hook help does not say it is steering, not a boundary")
	}
}

func TestVersionWithBuildMetadata(t *testing.T) {
	sha, built, rel := CommitSHA, BuildTime, ReleaseVersion
	t.Cleanup(func() { CommitSHA, BuildTime, ReleaseVersion = sha, built, rel })

	if rel != "dev" {
		t.Errorf("ReleaseVersion defaults to %q, want dev", rel)
	}
	CommitSHA, BuildTime = "", ""
	if got := Version(); got != "edict dev (unlabeled local build)" {
		t.Errorf("unlabeled: %q", got)
	}
	BuildTime = "2026-11-04T00:00:00Z"
	if got := Version(); got != "edict dev (built 2026-11-04T00:00:00Z)" {
		t.Errorf("build time only: %q", got)
	}
	CommitSHA, BuildTime = "abc1234", ""
	if got := Version(); got != "edict dev (commit abc1234)" {
		t.Errorf("commit only: %q", got)
	}
	BuildTime = "2026-11-04T00:00:00Z"
	if got := Version(); got != "edict dev (commit abc1234, built 2026-11-04T00:00:00Z)" {
		t.Errorf("full: %q", got)
	}
	ReleaseVersion = "1.2.0"
	if got := Version(); got != "edict 1.2.0 (commit abc1234, built 2026-11-04T00:00:00Z)" {
		t.Errorf("release: %q", got)
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("closed") }

func TestRequestedOutputWriteFailureExitsOne(t *testing.T) {
	for _, args := range [][]string{{"--version"}, {"--help"}, {"hook", "--help"}, {"preflight", "--help"}, {"mcp", "--help"}} {
		var errOut bytes.Buffer
		if code := Run(args, strings.NewReader(""), failingWriter{}, &errOut); code != 1 {
			t.Errorf("Run(%q) with a failing stdout = %d, want 1", args, code)
		}
	}
}
