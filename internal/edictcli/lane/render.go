package lane

import (
	"fmt"
	"strings"
	"time"

	"github.com/mattn/go-runewidth"
)

// StatusText is a status for a person to read.
func StatusText(s Status) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Change %s  %s\n", Short(s.EnvelopeID), Mark(s.State))
	if s.Summary != "" {
		fmt.Fprintf(&b, "  %s\n", Clean(s.Summary))
	}
	if s.State == "awaiting_approval" {
		var names []string
		for _, p := range s.WaitingOn {
			names = append(names, Clean(p.DisplayName))
		}
		if len(names) > 0 {
			fmt.Fprintf(&b, "  Waiting on: %s\n", strings.Join(names, ", "))
		}
		if s.ExpiresAt != nil {
			fmt.Fprintf(&b, "  Approval window ends: %s\n", s.ExpiresAt.Local().Format("2006-01-02 15:04 MST"))
		}
	}
	if s.ApprovalURL != "" && !Terminal(s.State) {
		fmt.Fprintf(&b, "  Approve in the web app: %s\n", Clean(s.ApprovalURL))
	}
	if p := s.Refusal; p != nil {
		fmt.Fprintf(&b, "  Why: %s\n", Clean(p.Detail))
		if p.Rule != "" {
			fmt.Fprintf(&b, "  Rule: %s\n", Clean(p.Rule))
		}
		if p.Remedy != "" {
			fmt.Fprintf(&b, "  What you can do: %s\n", Clean(p.Remedy))
		}
	}
	if f := s.Failure; f != nil {
		fmt.Fprintf(&b, "  Why: %s\n", Clean(f.Reason))
	}
	if p := s.Pause; p != nil {
		fmt.Fprintf(&b, "  Paused for an operator: %s\n", Clean(p.Reason))
		if p.OperatorURL != "" {
			fmt.Fprintf(&b, "  Operator page: %s\n", Clean(p.OperatorURL))
		}
	}
	if s.ReceiptID != "" {
		fmt.Fprintf(&b, "  Receipt: %s (edict receipt %s)\n", Short(s.ReceiptID), Clean(s.ReceiptID))
	}
	if s.NextStep != "" {
		fmt.Fprintf(&b, "  Next: %s\n", Clean(s.NextStep))
	}
	return b.String()
}

// Receipt is the part of a receipt the card shows.
type Receipt struct {
	Receipt struct {
		ID         string `json:"id"`
		EnvelopeID string `json:"envelope_id"`
		Summary    string `json:"summary"`
		Outcome    string `json:"outcome"`
		Tier       string `json:"tier,omitempty"`
		// Exceptions is nil when the field is missing or null, which is
		// not the same as an explicit empty list.
		Exceptions *[]Exception `json:"exceptions"`
		Timeline   []struct {
			Event string    `json:"event"`
			At    time.Time `json:"at"`
		} `json:"timeline"`
		Agent struct {
			Client struct {
				Name string `json:"name"`
			} `json:"client"`
		} `json:"agent"`
		Approval *struct {
			Mode      string `json:"mode"`
			Approvers []struct {
				Principal Person `json:"principal"`
				Decision  string `json:"decision"`
			} `json:"approvers"`
		} `json:"approval,omitempty"`
		Undo *Undo `json:"undo,omitempty"`
	} `json:"receipt"`
}

// Exception is one exception a receipt records.
type Exception struct {
	Summary string `json:"summary"`
}

// cols measures text in terminal columns. Box-drawing characters have an
// ambiguous width that go-runewidth counts as 2 in East Asian locales; the
// card always counts them as 1, so its borders and rows stay aligned
// whatever the locale.
var cols = func() *runewidth.Condition {
	c := runewidth.NewCondition()
	c.EastAsianWidth = false
	return c
}()

// Box styles: rounded corners, or plain ASCII for NO_COLOR and terminals
// that cannot draw them.
type Box struct{ TL, TR, BL, BR, H, V string }

var (
	Rounded = Box{"╭", "╮", "╰", "╯", "─", "│"}
	ASCII   = Box{"+", "+", "+", "+", "-", "|"}
)

// cardWidth is the widest a card's text gets before it wraps.
const cardWidth = 72

// ReceiptCard draws a receipt as a card.
func ReceiptCard(r Receipt, box Box) string {
	return card("Receipt "+Short(r.Receipt.ID), wrapAll(ReceiptLines(r)), box)
}

// ReceiptLines are the lines of a receipt card, unwrapped.
func ReceiptLines(r Receipt) []string {
	rc := r.Receipt
	lines := []string{Mark(rc.Outcome), Clean(rc.Summary), ""}
	if rc.Tier != "" {
		lines = append(lines, "Tier: "+Clean(rc.Tier))
	}
	if name := rc.Agent.Client.Name; name != "" {
		lines = append(lines, "Asked by agent: "+Clean(name))
	}
	if a := rc.Approval; a != nil {
		var who []string
		for _, p := range a.Approvers {
			who = append(who, Clean(p.Principal.DisplayName)+" ("+Clean(p.Decision)+")")
		}
		if len(who) > 0 {
			lines = append(lines, "Decisions: "+strings.Join(who, ", "))
		} else {
			lines = append(lines, "Approval: "+Clean(a.Mode))
		}
	}
	if n := len(rc.Timeline); n > 0 {
		lines = append(lines, "When: "+rc.Timeline[0].At.Local().Format("2006-01-02 15:04")+" to "+
			rc.Timeline[n-1].At.Local().Format("15:04 MST"))
	}
	switch {
	case rc.Exceptions == nil:
		lines = append(lines, "Exceptions: not reported")
	case len(*rc.Exceptions) == 0:
		lines = append(lines, "Exceptions: none")
	}
	var exceptions []Exception
	if rc.Exceptions != nil {
		exceptions = *rc.Exceptions
	}
	for _, e := range exceptions {
		lines = append(lines, "!! Exception: "+Clean(e.Summary))
	}
	if u := rc.Undo; u != nil {
		if u.Available {
			lines = append(lines, "Undo: available, "+Clean(u.Summary)+" (edict undo "+Clean(rc.ID)+")")
		} else {
			lines = append(lines, "Undo: not available, "+Clean(u.Reason))
		}
	}
	return lines
}

// card draws lines in a box with title in its top border.
func card(title string, lines []string, box Box) string {
	w := cols.StringWidth(title) + 2
	for _, l := range lines {
		w = max(w, cols.StringWidth(l))
	}
	var b strings.Builder
	top := box.H + " " + title + " "
	b.WriteString(box.TL + top + strings.Repeat(box.H, w+2-cols.StringWidth(top)) + box.TR + "\n")
	for _, l := range lines {
		b.WriteString(box.V + " " + l + strings.Repeat(" ", w-cols.StringWidth(l)) + " " + box.V + "\n")
	}
	b.WriteString(box.BL + strings.Repeat(box.H, w+2) + box.BR + "\n")
	return b.String()
}

func wrapAll(lines []string) []string {
	var out []string
	for _, l := range lines {
		out = append(out, wrapLine(l, cardWidth)...)
	}
	return out
}

// cutWidth splits s after as many whole characters as fit in width display
// columns, always at least one, so a wide character is never split.
func cutWidth(s string, width int) (string, string) {
	w := 0
	for i, r := range s {
		rw := cols.RuneWidth(r)
		if w+rw > width && i > 0 {
			return s[:i], s[i:]
		}
		w += rw
	}
	return s, ""
}

func wrapLine(s string, width int) []string {
	if cols.StringWidth(s) <= width {
		return []string{s}
	}
	var out []string
	line := ""
	for _, word := range strings.Fields(s) {
		for cols.StringWidth(word) > width {
			if line != "" {
				out = append(out, line)
				line = ""
			}
			head, rest := cutWidth(word, width)
			out = append(out, head)
			word = rest
		}
		switch {
		case line == "":
			line = word
		case cols.StringWidth(line)+1+cols.StringWidth(word) > width:
			out = append(out, line)
			line = word
		default:
			line += " " + word
		}
	}
	if line != "" {
		out = append(out, line)
	}
	return out
}
