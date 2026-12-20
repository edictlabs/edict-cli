package lane

import (
	"strings"
	"testing"

	"github.com/mattn/go-runewidth"
)

// Wide characters are wrapped by display width: no line overflows and no
// character is split.
func TestWrapWideCharacters(t *testing.T) {
	cjk := strings.Repeat("变更", 40)           // 80 characters, 160 columns
	emoji := strings.Repeat("\U0001F680", 45) // 45 rockets, 90 columns
	for _, in := range []string{cjk, emoji, "short " + cjk + " tail", strings.Repeat("x", 200)} {
		lines := wrapLine(in, cardWidth)
		if strings.ReplaceAll(strings.Join(lines, ""), " ", "") != strings.ReplaceAll(in, " ", "") {
			t.Errorf("text lost or split: %q", lines)
		}
		for _, l := range lines {
			if runewidth.StringWidth(l) > cardWidth {
				t.Errorf("line is %d columns: %q", runewidth.StringWidth(l), l)
			}
		}
	}
	var r Receipt
	r.Receipt.Summary = cjk
	r.Receipt.Outcome = "executed"
	card := ReceiptCard(r, ASCII)
	rows := strings.Split(strings.TrimSuffix(card, "\n"), "\n")
	for _, row := range rows {
		if runewidth.StringWidth(row) != runewidth.StringWidth(rows[0]) {
			t.Errorf("ragged row %q", row)
		}
	}
}
