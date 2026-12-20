package mcpsetup

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/edictlabs/edict-cli/internal/edictcli/configfile"
)

var update = flag.Bool("update", false, "rewrite the golden files")

const testURL = "https://platform.edictlabs.ai/api/v1/mcp"

// Inputs use CONTAINER for the client's container key, so one input set
// covers every client writer. Each case has a golden file per client and
// operation under testdata/<client>/<op>/<case>.golden.
var installInputs = map[string]string{
	"missing":          "",
	"empty-object":     "{}\n",
	"other-keys":       "{\n  \"theme\": \"dark\",\n  \"projects\": {\n    \"/a\": {\"x\": 1}\n  }\n}\n",
	"other-servers":    "{\n  \"CONTAINER\": {\n    \"github\": {\n      \"url\": \"https://api.githubcopilot.com/mcp/\"\n    }\n  },\n  \"theme\": \"dark\"\n}\n",
	"four-spaces":      "{\n    \"CONTAINER\": {\n        \"github\": {\n            \"url\": \"https://x\"\n        }\n    }\n}\n",
	"tabs":             "{\n\t\"CONTAINER\": {\n\t\t\"github\": {\n\t\t\t\"url\": \"https://x\"\n\t\t}\n\t}\n}\n",
	"one-line":         `{"CONTAINER":{"github":{"url":"https://x"}},"theme":"dark"}`,
	"empty-container":  "{\n  \"CONTAINER\": {}\n}\n",
	"crlf":             "{\r\n  \"CONTAINER\": {\r\n    \"github\": {\r\n      \"url\": \"https://x\"\r\n    }\r\n  }\r\n}\r\n",
	"stale-url":        "{\n  \"CONTAINER\": {\n    \"edict\": {\n      \"url\": \"https://old.example.com/api/v1/mcp\"\n    },\n    \"github\": {\n      \"url\": \"https://x\"\n    }\n  }\n}\n",
	"escaped-keys":     "{\n  \"a\\\"b}\": \"x\\\\y{\",\n  \"CONTAINER\": {\n    \"we\\\"ird\": {\"url\": \"https://x/}\"}\n  }\n}\n",
	"no-final-newline": "{\n  \"CONTAINER\": {\n    \"github\": {\"url\": \"https://x\"}\n  }\n}",
}

var uninstallInputs = map[string]string{
	"edict-only":   "{\n  \"CONTAINER\": {\n    \"edict\": {\n      \"url\": \"https://x\"\n    }\n  },\n  \"theme\": \"dark\"\n}\n",
	"edict-first":  "{\n  \"CONTAINER\": {\n    \"edict\": {\n      \"url\": \"https://x\"\n    },\n    \"github\": {\n      \"url\": \"https://y\"\n    }\n  }\n}\n",
	"edict-middle": "{\n  \"CONTAINER\": {\n    \"a\": {\"url\": \"https://a\"},\n    \"edict\": {\"url\": \"https://x\"},\n    \"b\": {\"url\": \"https://b\"}\n  }\n}\n",
	"edict-last":   "{\n  \"CONTAINER\": {\n    \"github\": {\n      \"url\": \"https://y\"\n    },\n    \"edict\": {\n      \"url\": \"https://x\"\n    }\n  }\n}\n",
	"one-line":     `{"CONTAINER":{"github":{"url":"https://y"},"edict":{"url":"https://x"}}}`,
}

func fileClients() []Client {
	var out []Client
	for _, c := range Clients {
		if c.path != nil && !c.codexCLI {
			out = append(out, c)
		}
	}
	return out
}

func checkGolden(t *testing.T, path string, got []byte) {
	t.Helper()
	if *update {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden (run go test -update): %v", err)
	}
	if string(got) != string(want) {
		t.Errorf("%s mismatch:\n--- got\n%s\n--- want\n%s", path, got, want)
	}
}

func TestInstallWritersGolden(t *testing.T) {
	for _, c := range fileClients() {
		for name, in := range installInputs {
			t.Run(c.ID+"/"+name, func(t *testing.T) {
				data := []byte(strings.ReplaceAll(in, "CONTAINER", c.container))
				value := c.entry(testURL)
				got, status, err := setEntry(data, c.container, ServerName, value)
				if err != nil {
					t.Fatal(err)
				}
				wantStatus := Added
				if name == "stale-url" {
					wantStatus = Updated
				}
				if status != wantStatus {
					t.Errorf("status = %s, want %s", status, wantStatus)
				}
				if err := othersPreserved(data, got, c.container, ServerName); err != nil {
					t.Errorf("other content changed: %v", err)
				}
				raw, ok, err := lookupEntry(got, c.container, ServerName)
				if err != nil || !ok {
					t.Fatalf("entry not readable after edit: %v", err)
				}
				if same, err := configfile.ValueEqual(raw, value); err != nil || !same {
					t.Errorf("entry = %s", raw)
				}
				if strings.Contains(string(data), "\r\n") && strings.Count(string(got), "\n") != strings.Count(string(got), "\r\n") {
					t.Error("line endings were mixed")
				}
				checkGolden(t, filepath.Join("testdata", c.ID, "install", name+".golden"), got)

				// Idempotent: a second install changes nothing.
				again, status, err := setEntry(got, c.container, ServerName, value)
				if err != nil || status != Unchanged || string(again) != string(got) {
					t.Errorf("second install: status %s, err %v, changed %v", status, err, string(again) != string(got))
				}
			})
		}
	}
}

func TestUninstallWritersGolden(t *testing.T) {
	for _, c := range fileClients() {
		for name, in := range uninstallInputs {
			t.Run(c.ID+"/"+name, func(t *testing.T) {
				data := []byte(strings.ReplaceAll(in, "CONTAINER", c.container))
				got, status, err := deleteEntry(data, c.container, ServerName)
				if err != nil {
					t.Fatal(err)
				}
				if status != Removed {
					t.Errorf("status = %s, want removed", status)
				}
				if _, ok, err := lookupEntry(got, c.container, ServerName); err != nil || ok {
					t.Fatalf("entry still present or unreadable: %v", err)
				}
				if err := othersPreserved(data, got, c.container, ServerName); err != nil {
					t.Errorf("other content changed: %v", err)
				}
				checkGolden(t, filepath.Join("testdata", c.ID, "uninstall", name+".golden"), got)
				again, status, err := deleteEntry(got, c.container, ServerName)
				if err != nil || status != Absent || string(again) != string(got) {
					t.Errorf("second uninstall: status %s, err %v", status, err)
				}
			})
		}
	}
}

// TestInstallThenUninstallRoundTrip: removing what install added gives
// back the original document, byte for byte, when install added a member
// to an existing container.
func TestInstallThenUninstallRoundTrip(t *testing.T) {
	for _, c := range fileClients() {
		for _, name := range []string{"other-servers", "four-spaces", "tabs", "one-line", "crlf", "escaped-keys", "no-final-newline", "empty-container"} {
			in := []byte(strings.ReplaceAll(installInputs[name], "CONTAINER", c.container))
			added, _, err := setEntry(in, c.container, ServerName, c.entry(testURL))
			if err != nil {
				t.Fatal(err)
			}
			back, _, err := deleteEntry(added, c.container, ServerName)
			if err != nil {
				t.Fatal(err)
			}
			want := string(in)
			if name == "empty-container" {
				want = "{\n  \"" + c.container + "\": {}\n}\n"
			}
			if string(back) != want {
				t.Errorf("%s/%s: re-encode changed the value\n got %q\nwant %q", c.ID, name, back, want)
			}
		}
	}
}

func TestEditorRefuses(t *testing.T) {
	cases := []struct {
		name, in, want string
	}{
		{"line comment", "{\n  // mine\n  \"mcpServers\": {}\n}\n", "not plain JSON"},
		{"trailing comma", "{\"mcpServers\": {\"a\": {},}}", "not plain JSON"},
		{"top-level array", "[]", "not a JSON object"},
		{"container null", "{\"mcpServers\": null}", "is not a JSON object"},
		{"container string", "{\"mcpServers\": \"x\"}", "is not a JSON object"},
		{"duplicate container", "{\"mcpServers\": {}, \"mcpServers\": {}}", "duplicates"},
		{"duplicate entry", "{\"mcpServers\": {\"edict\": {}, \"edict\": {}}}", "duplicates"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := setEntry([]byte(tc.in), "mcpServers", ServerName, urlEntry{URL: testURL}); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("install err = %v, want %q", err, tc.want)
			}
			if _, _, err := deleteEntry([]byte(tc.in), "mcpServers", ServerName); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("uninstall err = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestUninstallAbsent(t *testing.T) {
	for _, in := range []string{"", "{}", "{\"theme\": 1}", "{\"mcpServers\": {\"github\": {}}}"} {
		got, status, err := deleteEntry([]byte(in), "mcpServers", ServerName)
		if err != nil || status != Absent || string(got) != in {
			t.Errorf("%q: status %s, err %v, got %q", in, status, err, got)
		}
	}
}

func TestOthersPreservedCatchesDamage(t *testing.T) {
	before := []byte(`{"theme": "dark", "mcpServers": {"github": {"url": "https://x"}}}`)
	for _, after := range []string{
		`{"mcpServers": {"github": {"url": "https://x"}, "edict": {}}}`,
		`{"theme": "light", "mcpServers": {"github": {"url": "https://x"}, "edict": {}}}`,
		`{"theme": "dark", "mcpServers": {"edict": {}}}`,
		`{"theme": "dark", "extra": 1, "mcpServers": {"github": {"url": "https://x"}}}`,
	} {
		if err := othersPreserved(before, []byte(after), "mcpServers", ServerName); err == nil {
			t.Errorf("damage not caught: %s", after)
		}
	}
}
