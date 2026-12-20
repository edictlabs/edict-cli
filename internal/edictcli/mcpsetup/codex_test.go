package mcpsetup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeCodex stands in for the codex CLI: it keeps the edict entry's URL
// and records every command that would change it.
type fakeCodex struct {
	url     string
	present bool
	calls   []string
	listErr error
	addErr  error
	// ignoreAdd makes add succeed without adding, as a broken client would.
	ignoreAdd bool
}

func (f *fakeCodex) run(_ context.Context, name string, args []string, out io.Writer) ([]byte, error) {
	if name != "codex" {
		return nil, fmt.Errorf("ran %s", name)
	}
	cmd := strings.Join(args, " ")
	switch {
	case cmd == "mcp list --json":
		if f.listErr != nil {
			return nil, f.listErr
		}
		if !f.present {
			return []byte(`[{"name":"other","transport":{"type":"stdio","command":"x"}}]`), nil
		}
		return fmt.Appendf(nil, `[{"name":"edict","transport":{"type":"streamable_http","url":%q}}]`, f.url), nil
	case strings.HasPrefix(cmd, "mcp add edict --url "):
		f.calls = append(f.calls, cmd)
		if f.addErr != nil {
			return nil, f.addErr
		}
		if out != nil {
			if _, err := fmt.Fprintln(out, "Added global MCP server 'edict'."); err != nil {
				return nil, err
			}
		}
		if !f.ignoreAdd {
			f.present, f.url = true, args[4]
		}
		return nil, nil
	case cmd == "mcp remove edict":
		f.calls = append(f.calls, cmd)
		f.present, f.url = false, ""
		return nil, nil
	}
	return nil, fmt.Errorf("unexpected codex %s", cmd)
}

func codexLoc(t *testing.T) Locations {
	t.Helper()
	loc := testLoc(t)
	if err := os.MkdirAll(filepath.Join(loc.Home, ".codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	return loc
}

func TestCodexDetectedOnlyWithItsDirectory(t *testing.T) {
	if _, err := Select(nil, testLoc(t)); err == nil {
		t.Fatal("codex detected without ~/.codex")
	}
	got, err := Select(nil, codexLoc(t))
	if err != nil || len(got) != 1 || got[0].ID != "codex" {
		t.Fatalf("Select = %v, %v", got, err)
	}
	loc := testLoc(t)
	loc.CodexHome = filepath.Join(loc.Home, "codex-home")
	if err := os.MkdirAll(loc.CodexHome, 0o700); err != nil {
		t.Fatal(err)
	}
	got, err = Select(nil, loc)
	if err != nil || len(got) != 1 || got[0].ID != "codex" {
		t.Fatalf("Select with CODEX_HOME = %v, %v", got, err)
	}
}

func TestCodexInstall(t *testing.T) {
	cases := []struct {
		name       string
		fake       fakeCodex
		dryRun     bool
		wantStatus Status
		wantCalls  []string
		wantDiff   string
	}{
		{"absent", fakeCodex{}, false, Added, []string{"mcp add edict --url " + testURL}, "$ codex mcp add edict --url " + testURL + "\n"},
		{"same url", fakeCodex{present: true, url: testURL}, false, Unchanged, nil, ""},
		{"other url", fakeCodex{present: true, url: "https://old.example/api/v1/mcp"}, false, Updated,
			[]string{"mcp add edict --url " + testURL}, "$ codex mcp add edict --url " + testURL + "\n"},
		{"dry run", fakeCodex{}, true, Added, nil, "$ codex mcp add edict --url " + testURL + "\n"},
		{"list fails", fakeCodex{listErr: errors.New("boom")}, false, Failed, nil, ""},
		{"add fails", fakeCodex{addErr: errors.New("exit status 1")}, false, Failed, []string{"mcp add edict --url " + testURL}, ""},
		{"add has no effect", fakeCodex{ignoreAdd: true}, false, Failed, []string{"mcp add edict --url " + testURL}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := tc.fake
			var shown strings.Builder
			out, err := Install(Options{Clients: []string{"codex"}, MCPURL: testURL, DryRun: tc.dryRun, Loc: codexLoc(t), Run: f.run,
				ClientOutput: &shown, Interactive: true})
			if err != nil {
				t.Fatal(err)
			}
			o := out[0]
			if o.Status != tc.wantStatus || strings.Join(f.calls, "|") != strings.Join(tc.wantCalls, "|") {
				t.Fatalf("status %s calls %q (message %q), want %s %q", o.Status, f.calls, o.Message, tc.wantStatus, tc.wantCalls)
			}
			if tc.wantStatus != Failed && o.Diff != tc.wantDiff {
				t.Errorf("diff = %q, want %q", o.Diff, tc.wantDiff)
			}
			if tc.wantStatus == Failed && o.Message == "" {
				t.Error("failure has no message")
			}
			if tc.name == "absent" && !strings.Contains(shown.String(), "Added global MCP server") {
				t.Errorf("codex output not passed through: %q", shown.String())
			}
			if !strings.HasSuffix(o.Path, filepath.Join(".codex", "config.toml")) {
				t.Errorf("path = %q", o.Path)
			}
		})
	}
}

func TestCodexUninstall(t *testing.T) {
	f := fakeCodex{present: true, url: testURL}
	out, err := Uninstall(Options{Clients: []string{"codex"}, Loc: codexLoc(t), Run: f.run})
	if err != nil || out[0].Status != Removed || strings.Join(f.calls, "|") != "mcp remove edict" {
		t.Fatalf("remove: %v %v %q", out, err, f.calls)
	}
	out, err = Uninstall(Options{Clients: []string{"codex"}, Loc: codexLoc(t), Run: f.run})
	if err != nil || out[0].Status != Absent || len(f.calls) != 1 {
		t.Fatalf("second remove: %v %v %q", out, err, f.calls)
	}
}

// A failed add leaves the entry Codex had: nothing is removed first.
func TestCodexFailedUpdateKeepsTheEntry(t *testing.T) {
	f := fakeCodex{present: true, url: "https://old.example/api/v1/mcp", addErr: errors.New("exit status 1")}
	out, err := Install(Options{Clients: []string{"codex"}, MCPURL: testURL, Loc: codexLoc(t), Run: f.run, Interactive: true})
	if err != nil || out[0].Status != Failed || !f.present || f.url != "https://old.example/api/v1/mcp" {
		t.Fatalf("status %s, present %v, url %q", out[0].Status, f.present, f.url)
	}
}

// Without a person at a terminal, Codex is not asked to sign in: the
// command to run is given instead.
func TestCodexWithoutTerminalIsLeftToThePerson(t *testing.T) {
	f := fakeCodex{}
	out, err := Install(Options{Clients: []string{"codex"}, MCPURL: testURL, Loc: codexLoc(t), Run: f.run})
	if err != nil || out[0].Status != Manual || len(f.calls) != 0 || !strings.Contains(out[0].Message, "codex mcp add edict --url '"+testURL+"'") {
		t.Fatalf("%+v, calls %v", out[0], f.calls)
	}
}
