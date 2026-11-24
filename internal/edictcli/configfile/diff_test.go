package configfile

import "testing"

func TestRedactLine(t *testing.T) {
	got := redactLine(`  "a\"b": "x\"y", "n": 1, "k": "keep", "t": true`, map[string]bool{"keep": true})
	if want := `  "a\"b": "<redacted>", "n": 1, "k": "keep", "t": true`; got != want {
		t.Errorf("redactLine = %s, want %s", got, want)
	}
}

func TestUnifiedDiff(t *testing.T) {
	cases := []struct {
		name, old, new, want string
	}{
		{"same", "a\n", "a\n", ""},
		{"new file", "", "{\n}\n", "--- /dev/null\n+++ b/f.json\n@@ -0,0 +1,2 @@\n+{\n+}\n"},
		{"removed file", "{\n}\n", "", "--- a/f.json\n+++ /dev/null\n@@ -1,2 +0,0 @@\n-{\n-}\n"},
		{
			"insert in the middle",
			"1\n2\n3\n4\n5\n6\n7\n8\n",
			"1\n2\n3\n4\nX\n5\n6\n7\n8\n",
			"--- a/f.json\n+++ b/f.json\n@@ -2,6 +2,7 @@\n 2\n 3\n 4\n+X\n 5\n 6\n 7\n",
		},
		{
			"replace a line",
			"a\nb\nc\n",
			"a\nB\nc\n",
			"--- a/f.json\n+++ b/f.json\n@@ -1,3 +1,3 @@\n a\n-b\n+B\n c\n",
		},
		{
			"no final newline",
			"{}",
			"{\n}",
			"--- a/f.json\n+++ b/f.json\n@@ -1 +1,2 @@\n-{}\n\\ No newline at end of file\n+{\n+}\n\\ No newline at end of file\n",
		},
		{
			"delete a line",
			"a\nb\nc\n",
			"a\nc\n",
			"--- a/f.json\n+++ b/f.json\n@@ -1,3 +1,2 @@\n a\n-b\n c\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := UnifiedDiff("f.json", []byte(tc.old), []byte(tc.new), nil); got != tc.want {
				t.Errorf("diff:\n%s\nwant:\n%s", got, tc.want)
			}
		})
	}
}
