package mcpsetup

import (
	"context"
	"runtime"
	"strings"
	"testing"
)

func TestCodexCommandQuotes(t *testing.T) {
	got := codexCommand([]string{"mcp", "add", "edict", "--url", "http://127.0.0.1:8080/api/v1/mcp?a=1&b=2"})
	want := "$ codex mcp add edict --url 'http://127.0.0.1:8080/api/v1/mcp?a=1&b=2'\n"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if got := codexCommand([]string{"mcp", "remove", "edict"}); got != "$ codex mcp remove edict\n" {
		t.Errorf("plain arguments quoted: %q", got)
	}
	for _, a := range []string{"", "a\nb", "a\tb", "a\rb", "a\x1bb"} {
		if got := codexCommand([]string{a}); got != "$ codex "+shellQuote(a)+"\n" {
			t.Errorf("%q shown as %q", a, got)
		}
	}
}

// A failing command's own words reach the error.
func TestExecRunnerKeepsStderr(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	_, err := execRunner(context.Background(), "sh", []string{"-c", "echo 'not logged in\x1b[31m' >&2; exit 3"}, nil)
	if err == nil || !strings.Contains(err.Error(), "not logged in") || strings.Contains(err.Error(), "\x1b") {
		t.Fatalf("err = %v", err)
	}
}
