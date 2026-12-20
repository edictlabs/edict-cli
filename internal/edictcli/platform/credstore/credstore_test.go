package credstore

import (
	"strings"
	"testing"
)

func TestPrintable(t *testing.T) {
	for in, want := range map[string]string{
		"plain message":          "plain message",
		"bad\x1b[31mred\x00\n":   "bad[31mred",
		"ünïcødé":                "ncd",
		strings.Repeat("x", 300): strings.Repeat("x", 200) + "...",
	} {
		if got := printable(in); got != want {
			t.Errorf("printable(%q) = %q, want %q", in, got, want)
		}
	}
}
