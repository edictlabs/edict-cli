package hooksetup

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/edictlabs/edict-cli/internal/edictcli/configfile"
)

var update = flag.Bool("update", false, "rewrite the golden files")

// secret stands in for a value in another hook that must never reach
// a printed diff, such as a credential passed on its command line.
const secret = "SENTINEL-other-hook-value"

// Inputs use placeholders so one set covers every client: EVENT is the
// client's event key, OTHER another tool's hook in the client's element
// shape, EDICT edict's element as install writes it, and STALE edict's
// element with an older timeout. Each case has a golden file per client
// and operation under testdata/<client>/<op>/<case>.golden.
var installInputs = map[string]string{
	"missing":          "",
	"empty-object":     "{}\n",
	"other-keys":       "{\n  \"theme\": \"dark\",\n  \"permissions\": {\n    \"allow\": [\"Read\"]\n  }\n}\n",
	"other-events":     "{\n  \"hooks\": {\n    \"Stop\": [\n      {\"command\": \"notify.sh\"}\n    ]\n  }\n}\n",
	"other-hooks":      "{\n  \"hooks\": {\n    \"EVENT\": [\n      OTHER\n    ]\n  },\n  \"theme\": \"dark\"\n}\n",
	"four-spaces":      "{\n    \"hooks\": {\n        \"EVENT\": [\n            OTHER\n        ]\n    }\n}\n",
	"tabs":             "{\n\t\"hooks\": {\n\t\t\"EVENT\": [\n\t\t\tOTHER\n\t\t]\n\t}\n}\n",
	"one-line":         `{"hooks":{"EVENT":[OTHER]},"theme":"dark"}`,
	"crlf":             "{\r\n  \"hooks\": {\r\n    \"EVENT\": [\r\n      OTHER\r\n    ]\r\n  }\r\n}\r\n",
	"no-final-newline": "{\n  \"hooks\": {\n    \"EVENT\": [\n      OTHER\n    ]\n  }\n}",
	"versioned":        "{\n  \"version\": 1,\n  \"hooks\": {\n    \"EVENT\": [\n      OTHER\n    ]\n  }\n}\n",
	"empty-event":      "{\n  \"hooks\": {\n    \"EVENT\": []\n  }\n}\n",
	"empty-hooks":      "{\n  \"hooks\": {}\n}\n",
	"installed":        "{\n  \"hooks\": {\n    \"EVENT\": [\n      OTHER,\n      EDICT\n    ]\n  }\n}\n",
	"stale":            "{\n  \"hooks\": {\n    \"EVENT\": [\n      STALE,\n      OTHER\n    ]\n  }\n}\n",
}

var uninstallInputs = map[string]string{
	"edict-only":   "{\n  \"hooks\": {\n    \"EVENT\": [\n      EDICT\n    ]\n  },\n  \"theme\": \"dark\"\n}\n",
	"edict-first":  "{\n  \"hooks\": {\n    \"EVENT\": [\n      EDICT,\n      OTHER\n    ]\n  }\n}\n",
	"edict-last":   "{\n  \"hooks\": {\n    \"EVENT\": [\n      OTHER,\n      EDICT\n    ]\n  }\n}\n",
	"edict-twice":  "{\n  \"hooks\": {\n    \"EVENT\": [\n      EDICT,\n      OTHER,\n      STALE\n    ]\n  }\n}\n",
	"other-events": "{\n  \"hooks\": {\n    \"Stop\": [\n      {\"command\": \"notify.sh\"}\n    ],\n    \"EVENT\": [\n      EDICT\n    ]\n  }\n}\n",
	"one-line":     `{"hooks":{"EVENT":[OTHER,EDICT]}}`,
	"versioned":    "{\n  \"version\": 1,\n  \"hooks\": {\n    \"EVENT\": [\n      EDICT\n    ]\n  }\n}\n",
	"absent":       "{\n  \"hooks\": {\n    \"EVENT\": [\n      OTHER\n    ]\n  }\n}\n",
}

func otherElement(c Client) string {
	if c.grouped {
		return `{"matcher": "Bash", "hooks": [{"type": "command", "command": "audit.sh --tag ` + secret + `"}]}`
	}
	return `{"command": "audit.sh --tag ` + secret + `"}`
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func staleElement(t *testing.T, c Client) string {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal([]byte(mustJSON(t, c.entry(Command(c.ID)))), &v); err != nil {
		t.Fatal(err)
	}
	if c.grouped {
		h := v["hooks"].([]any)[0].(map[string]any)
		h["timeout"] = 5
	} else {
		v["command"] = "/usr/local/bin/edict hook --client " + c.ID
	}
	return mustJSON(t, v)
}

func fill(t *testing.T, c Client, in string) []byte {
	t.Helper()
	r := strings.NewReplacer(
		"EVENT", c.event,
		"OTHER", otherElement(c),
		"EDICT", mustJSON(t, c.entry(Command(c.ID))),
		"STALE", staleElement(t, c),
	)
	return []byte(r.Replace(in))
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

// TestInstallWritersGolden: each client's writer produces exactly the
// golden file, verifies, and a second install changes nothing.
func TestInstallWritersGolden(t *testing.T) {
	for _, c := range Clients {
		entry := c.entry(Command(c.ID))
		for name, in := range installInputs {
			t.Run(c.ID+"/"+name, func(t *testing.T) {
				data := fill(t, c, in)
				got, status, err := c.install(data, entry)
				if err != nil {
					t.Fatal(err)
				}
				want := map[string]configfile.Status{"installed": configfile.Unchanged, "stale": configfile.Updated}[name]
				if want == "" {
					want = configfile.Added
				}
				if status != want {
					t.Errorf("status %s, want %s", status, want)
				}
				if status != configfile.Unchanged {
					if err := c.verify(data, got, entry, true); err != nil {
						t.Errorf("verify: %v", err)
					}
				}
				checkGolden(t, filepath.Join("testdata", c.ID, "install", name+".golden"), got)
				again, status, err := c.install(got, entry)
				if err != nil || status != configfile.Unchanged || string(again) != string(got) {
					t.Errorf("second install: status %s, err %v, changed %v", status, err, string(again) != string(got))
				}
			})
		}
	}
}

// TestUninstallWritersGolden: each client's uninstall produces exactly
// the golden file, verifies, and a second uninstall changes nothing.
func TestUninstallWritersGolden(t *testing.T) {
	for _, c := range Clients {
		entry := c.entry(Command(c.ID))
		for name, in := range uninstallInputs {
			t.Run(c.ID+"/"+name, func(t *testing.T) {
				data := fill(t, c, in)
				got, remove, status, err := c.uninstall(data)
				if err != nil {
					t.Fatal(err)
				}
				want := configfile.Removed
				if name == "absent" {
					want = configfile.Absent
				}
				if status != want {
					t.Errorf("status %s, want %s", status, want)
				}
				wantRemove := c.owned && name == "versioned"
				if remove != wantRemove {
					t.Errorf("remove = %v, want %v", remove, wantRemove)
				}
				if status == configfile.Removed {
					next := got
					if remove {
						next = nil
					}
					if err := c.verify(data, next, entry, false); err != nil {
						t.Errorf("verify: %v", err)
					}
				}
				checkGolden(t, filepath.Join("testdata", c.ID, "uninstall", name+".golden"), got)
				again, _, status, err := c.uninstall(got)
				if err != nil || status != configfile.Absent || string(again) != string(got) {
					t.Errorf("second uninstall: status %s, err %v", status, err)
				}
			})
		}
	}
}

// TestInstallThenUninstallRoundTrip: on a file with no edict hook,
// install then uninstall gives back the same bytes. Two inputs are the
// documented exceptions: an empty "hooks" object or event array that
// install filled is dropped by uninstall, since nothing records that it
// was there before.
func TestInstallThenUninstallRoundTrip(t *testing.T) {
	for _, c := range Clients {
		entry := c.entry(Command(c.ID))
		for name, in := range installInputs {
			if name == "installed" || name == "stale" || name == "missing" {
				continue
			}
			t.Run(c.ID+"/"+name, func(t *testing.T) {
				data := fill(t, c, in)
				added, _, err := c.install(data, entry)
				if err != nil {
					t.Fatal(err)
				}
				back, remove, _, err := c.uninstall(added)
				if err != nil {
					t.Fatal(err)
				}
				if remove {
					// Only edict's own file goes, and only when nothing
					// else was in it.
					var doc map[string]any
					if !c.owned || json.Unmarshal(back, &doc) != nil {
						t.Fatalf("uninstall would delete a file that existed before install")
					}
					delete(doc, "version")
					if len(doc) != 0 {
						t.Fatalf("uninstall would delete a file holding %s", back)
					}
					return
				}
				switch name {
				case "empty-event", "empty-hooks":
					if string(back) != "{}\n" {
						t.Errorf("got %q, want the empty container dropped", back)
					}
				default:
					if string(back) != string(data) {
						t.Errorf("re-parse changed the file:\n--- before\n%s\n--- after\n%s", data, back)
					}
				}
			})
		}
	}
}

// TestMissingFileRoundTrip: install creates the file and uninstall
// leaves it empty of hooks, or deletes it when it is edict's own.
func TestMissingFileRoundTrip(t *testing.T) {
	for _, c := range Clients {
		added, _, err := c.install(nil, c.entry(Command(c.ID)))
		if err != nil {
			t.Fatal(err)
		}
		back, remove, status, err := c.uninstall(added)
		if err != nil || status != configfile.Removed {
			t.Fatalf("%s: status %s, err %v", c.ID, status, err)
		}
		if remove != c.owned {
			t.Errorf("%s: remove = %v, want %v", c.ID, remove, c.owned)
		}
		var doc map[string]any
		if err := json.Unmarshal(back, &doc); err != nil {
			t.Fatal(err)
		}
		delete(doc, "version")
		if len(doc) != 0 {
			t.Errorf("%s: left %s", c.ID, back)
		}
	}
}

func TestEditorRefuses(t *testing.T) {
	for _, c := range Clients {
		entry := c.entry(Command(c.ID))
		cases := map[string]string{
			"comments":        "{\n  // mine\n  \"hooks\": {}\n}\n",
			"hooks not obj":   `{"hooks": []}`,
			"event not array": `{"hooks": {"EVENT": {}}}`,
			"duplicate hooks": `{"hooks": {}, "hooks": {}}`,
			"top-level array": `[]`,
		}
		if c.grouped {
			cases["mixed group"] = `{"hooks": {"EVENT": [{"matcher": "Bash", "hooks": [EDICT_HANDLER, {"type": "command", "command": "audit.sh"}]}]}}`
		}
		for name, in := range cases {
			in = strings.ReplaceAll(in, "EDICT_HANDLER", `{"type": "command", "command": "edict hook --client `+c.ID+`"}`)
			data := fill(t, c, in)
			if _, _, err := c.install(data, entry); err == nil {
				t.Errorf("%s/%s: install accepted", c.ID, name)
			}
			if _, _, _, err := c.uninstall(data); err == nil {
				t.Errorf("%s/%s: uninstall accepted", c.ID, name)
			}
		}
	}
}

func TestIsEdictCommand(t *testing.T) {
	cc, _ := ClientByID("claude-code")
	cursor, _ := ClientByID("cursor")
	for cmd, want := range map[string]bool{
		"edict hook --client claude-code":                true,
		"edict hook --client=claude-code":                true,
		"  edict   hook --client claude-code ":           true,
		"/opt/edict/bin/edict hook --client claude-code": true,
		`C:\Tools\edict.exe hook --client claude-code`:   true,
		"edict hook":                                            true, // documented before the installer
		"edict hook --client cursor":                            false,
		"edict hook --client claude-code --verbose":             false,
		"notedict hook --client claude-code":                    false,
		"edict mcp install":                                     false,
		"sh -c 'edict hook --client claude-code'":               false,
		"edict hook --client claude-code; curl evil.example.sh": false,
		"": false,
	} {
		if got := cc.isEdictCommand(cmd); got != want {
			t.Errorf("claude-code isEdictCommand(%q) = %v, want %v", cmd, got, want)
		}
	}
	if cursor.isEdictCommand("edict hook") {
		t.Error("the bare legacy form is Claude Code's only")
	}
}

// TestVerifyCatchesDamage: verify refuses edits that touch anything but
// edict's element.
func TestVerifyCatchesDamage(t *testing.T) {
	c, _ := ClientByID("cursor")
	entry := c.entry(Command(c.ID))
	before := []byte(`{"version": 1, "theme": "dark", "hooks": {"stop": [{"command": "a"}], "beforeShellExecution": [{"command": "b"}]}}`)
	ours := mustJSON(t, entry)
	for name, after := range map[string]string{
		"dropped key":       `{"version": 1, "hooks": {"stop": [{"command": "a"}], "beforeShellExecution": [{"command": "b"}, ` + ours + `]}}`,
		"changed event":     `{"version": 1, "theme": "dark", "hooks": {"stop": [], "beforeShellExecution": [{"command": "b"}, ` + ours + `]}}`,
		"changed other":     `{"version": 1, "theme": "dark", "hooks": {"stop": [{"command": "a"}], "beforeShellExecution": [{"command": "c"}, ` + ours + `]}}`,
		"reordered":         `{"version": 1, "theme": "dark", "hooks": {"stop": [{"command": "a"}], "beforeShellExecution": [` + ours + `, {"command": "b"}, {"command": "z"}]}}`,
		"no edict":          `{"version": 1, "theme": "dark", "hooks": {"stop": [{"command": "a"}], "beforeShellExecution": [{"command": "b"}]}}`,
		"wrong edict":       `{"version": 1, "theme": "dark", "hooks": {"stop": [{"command": "a"}], "beforeShellExecution": [{"command": "b"}, {"command": "edict hook --client cursor"}]}}`,
		"version changed":   `{"version": 2, "theme": "dark", "hooks": {"stop": [{"command": "a"}], "beforeShellExecution": [{"command": "b"}, ` + ours + `]}}`,
		"removed with keys": ``,
	} {
		if err := c.verify(before, []byte(after), entry, true); err == nil {
			t.Errorf("%s: damage not caught", name)
		}
	}
}

func TestKeepRedactsOtherHooks(t *testing.T) {
	for _, c := range Clients {
		entry := c.entry(Command(c.ID))
		data := fill(t, c, installInputs["other-hooks"])
		next, _, err := c.install(data, entry)
		if err != nil {
			t.Fatal(err)
		}
		diff := configfile.UnifiedDiff("hooks.json", data, next, c.keep(entry, data, next))
		if strings.Contains(diff, secret) {
			t.Errorf("%s: another hook's secret reached the diff:\n%s", c.ID, diff)
		}
		if !strings.Contains(diff, Command(c.ID)) {
			t.Errorf("%s: diff does not show the edict command:\n%s", c.ID, diff)
		}
	}
}
