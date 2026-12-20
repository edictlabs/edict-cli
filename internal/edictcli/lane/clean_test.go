package lane

import (
	"strings"
	"testing"
)

func TestCleanDropsHiddenCharacters(t *testing.T) {
	in := "Scale \u202Eipa\u202C to 4\u2066x\u2069 zero\u200Bwidth\uFEFF a\u2028b\u2029c bell\a esc\x1b[2J\nnext"
	got := Clean(in)
	for _, r := range []rune{'\u202E', '\u202C', '\u2066', '\u2069', '\u200B', '\uFEFF', '\u2028', '\u2029', '\a', '\x1b', '\n'} {
		if strings.ContainsRune(got, r) {
			t.Errorf("Clean kept %U: %q", r, got)
		}
	}
	if !strings.Contains(got, "zerowidth") || !strings.Contains(got, "abc") || !strings.Contains(got, " next") {
		t.Errorf("Clean = %q", got)
	}
	if Short("\u202Eabcdefghijk") != "abcdefgh" {
		t.Errorf("Short = %q", Short("\u202Eabcdefghijk"))
	}
}
