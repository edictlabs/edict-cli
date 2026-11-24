package configfile

import (
	"encoding/json"
	"testing"
)

type elem struct {
	Command string `json:"command"`
}

// arrayOf returns the "a" array of a one-member document.
func arrayOf(t *testing.T, data []byte) Array {
	t.Helper()
	top, err := TopObject(data)
	if err != nil {
		t.Fatal(err)
	}
	m, ok, err := top.Find("a")
	if err != nil || !ok {
		t.Fatalf("find a: %v %v", ok, err)
	}
	arr, err := ParseArray(data, m.ValStart)
	if err != nil {
		t.Fatal(err)
	}
	return arr
}

func TestAppendAndRemoveElement(t *testing.T) {
	cases := map[string]struct{ in, appended string }{
		"empty":     {"{\n  \"a\": []\n}\n", "{\n  \"a\": [\n    {\n      \"command\": \"x\"\n    }\n  ]\n}\n"},
		"one":       {"{\n  \"a\": [\n    {\"command\": \"y\"}\n  ]\n}\n", "{\n  \"a\": [\n    {\"command\": \"y\"},\n    {\n      \"command\": \"x\"\n    }\n  ]\n}\n"},
		"one-line":  {`{"a":[{"command":"y"}]}`, `{"a":[{"command":"y"}, {"command":"x"}]}`},
		"tabs":      {"{\n\t\"a\": [\n\t\t1\n\t]\n}\n", "{\n\t\"a\": [\n\t\t1,\n\t\t{\n\t\t\t\"command\": \"x\"\n\t\t}\n\t]\n}\n"},
		"crlf":      {"{\r\n  \"a\": [\r\n    1\r\n  ]\r\n}\r\n", "{\r\n  \"a\": [\r\n    1,\r\n    {\r\n      \"command\": \"x\"\r\n    }\r\n  ]\r\n}\r\n"},
		"brackets":  {"{\n  \"a\": [\"]\\\"[\"]\n}\n", "{\n  \"a\": [\"]\\\"[\", {\"command\":\"x\"}]\n}\n"},
		"nested":    {"{\n  \"a\": [\n    [1, [2]],\n    {\"k\": [3]}\n  ]\n}\n", "{\n  \"a\": [\n    [1, [2]],\n    {\"k\": [3]},\n    {\n      \"command\": \"x\"\n    }\n  ]\n}\n"},
		"no-spaces": {"{\"a\":[1,2]}", "{\"a\":[1,2, {\"command\":\"x\"}]}"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			in := []byte(tc.in)
			got, err := AppendElement(in, arrayOf(t, in), elem{Command: "x"})
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.appended {
				t.Errorf("append:\n%s\nwant:\n%s", got, tc.appended)
			}
			if !json.Valid(got) {
				t.Fatalf("invalid JSON: %s", got)
			}
			arr := arrayOf(t, got)
			back := RemoveElement(got, arr, len(arr.Elements)-1)
			// Removing the appended element restores the input, except
			// that an array that was empty keeps no inner whitespace.
			if string(back) != tc.in {
				t.Errorf("remove:\n%q\nwant:\n%q", back, tc.in)
			}
		})
	}
}

func TestRemoveElementPositions(t *testing.T) {
	in := []byte(`{"a": [1, 2, 3]}`)
	for idx, want := range []string{`{"a": [2, 3]}`, `{"a": [1, 3]}`, `{"a": [1, 2]}`} {
		if got := string(RemoveElement(in, arrayOf(t, in), idx)); got != want {
			t.Errorf("remove %d = %s, want %s", idx, got, want)
		}
	}
}

func TestReplaceElement(t *testing.T) {
	in := []byte("{\n  \"a\": [\n    {\"command\": \"old\"},\n    2\n  ]\n}\n")
	got, err := ReplaceElement(in, arrayOf(t, in).Elements[0], elem{Command: "new"})
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"a\": [\n    {\n      \"command\": \"new\"\n    },\n    2\n  ]\n}\n"
	if string(got) != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestParseRejects(t *testing.T) {
	if _, err := TopObject([]byte("{// c\n}")); err != ErrNotJSON {
		t.Errorf("JSONC: %v", err)
	}
	if _, err := TopObject([]byte("[]")); err == nil {
		t.Error("top-level array accepted")
	}
	if _, err := ParseArray([]byte("{}"), 0); err == nil {
		t.Error("object parsed as array")
	}
	if _, err := ParseObject([]byte("[]"), 0); err == nil {
		t.Error("array parsed as object")
	}
	// Bytes that never went through json.Valid are refused, not a panic.
	for _, in := range []string{`{`, `{"a"`, `{"a":`, `{"a":1`, `{"a" 1}`, `{"a":1 "b":2}`, `{1:2}`, `{"\`, `{"a":"\`} {
		if _, err := ParseObject([]byte(in), 0); err == nil {
			t.Errorf("ParseObject(%q) accepted", in)
		}
	}
	for _, in := range []string{`[`, `[1`, `[1 2]`, `[1,`, `["\`} {
		if _, err := ParseArray([]byte(in), 0); err == nil {
			t.Errorf("ParseArray(%q) accepted", in)
		}
	}
	top, err := TopObject([]byte(`{"a": 1, "a": 2}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := top.Find("a"); err == nil {
		t.Error("duplicate keys accepted")
	}
}
