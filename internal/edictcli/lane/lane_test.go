package lane

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/mattn/go-runewidth"
)

func TestExit(t *testing.T) {
	for state, want := range map[string]int{
		"executed": ExitDone, "awaiting_approval": ExitWaiting, "executing": ExitWaiting, "proposed": ExitWaiting,
		"refused": ExitRefused, "denied": ExitRefused, "expired": ExitRefused, "cancelled": ExitRefused, "failed": ExitFailed,
	} {
		if got := (Status{State: state}).Exit(); got != want {
			t.Errorf("%s: exit %d, want %d", state, got, want)
		}
	}
	if got := (Status{State: "executing", Pause: &Pause{}}).Exit(); got != ExitFailed {
		t.Errorf("paused: exit %d", got)
	}
}

func TestMarkHasWords(t *testing.T) {
	for _, s := range []string{"executed", "awaiting_approval", "refused", "failed", "executing", "weird\x1b[31m"} {
		m := Mark(s)
		if !strings.ContainsAny(m, "abcdefghijklmnopqrstuvwxyz") || strings.Contains(m, "\x1b") {
			t.Errorf("Mark(%q) = %q", s, m)
		}
	}
}

func TestStatusText(t *testing.T) {
	var s Status
	mustDecode(t, []byte(`{"envelope_id":"0123456789ab","state":"refused","summary":"Delete bucket\u001b[2J",
		"refusal":{"code":"policy_refused","detail":"Prod buckets are kept.","rule":"storage.keep_prod","remedy":"Ask an admin."},
		"next_step":"Tell the user."}`), &s)
	got := StatusText(s)
	for _, want := range []string{"Change 01234567  x  refused", "Why: Prod buckets are kept.", "Rule: storage.keep_prod", "What you can do: Ask an admin.", "Next: Tell the user."} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "\x1b") {
		t.Error("control character printed")
	}
	s = Status{}
	mustDecode(t, []byte(`{"envelope_id":"e","state":"awaiting_approval","summary":"x","approval_url":"https://e.example/a",
		"waiting_on":[{"display_name":"Ana"}],"next_step":"Show the link."}`), &s)
	if got := StatusText(s); !strings.Contains(got, "Approve in the web app: https://e.example/a") || !strings.Contains(got, "Waiting on: Ana") {
		t.Errorf("awaiting:\n%s", got)
	}
}

func TestReceiptCard(t *testing.T) {
	var r Receipt
	mustDecode(t, []byte(`{"receipt":{"id":"3f2a0000-1111","summary":"Scale checkout api from 2 to 4 tasks in checkout-prod, which is a long line that must wrap inside the card",
		"outcome":"executed","tier":"standard","exceptions":[],"agent":{"client":{"name":"Claude Code"}},
		"approval":{"mode":"people","approvers":[{"principal":{"display_name":"Ana"},"decision":"approve"}]},
		"undo":{"available":true,"summary":"Scale back to 2"}}}`), &r)
	for _, box := range []Box{Rounded, ASCII} {
		card := ReceiptCard(r, box)
		lines := strings.Split(strings.TrimSuffix(card, "\n"), "\n")
		width := utf8.RuneCountInString(lines[0])
		for _, l := range lines {
			if utf8.RuneCountInString(l) != width {
				t.Errorf("ragged line %q in:\n%s", l, card)
			}
		}
		for _, want := range []string{"Receipt 3f2a0000", "ok done", "Decisions: Ana (approve)", "Exceptions: none"} {
			if !strings.Contains(card, want) {
				t.Errorf("missing %q in:\n%s", want, card)
			}
		}
		if box == ASCII && strings.ContainsAny(card, "╭│╯") {
			t.Errorf("ASCII card has box drawing:\n%s", card)
		}
	}
}

func mustDecode(t *testing.T, b []byte, v any) {
	t.Helper()
	if err := json.Unmarshal(b, v); err != nil {
		t.Fatal(err)
	}
}

func TestPlanTree(t *testing.T) {
	if PlanTree(Envelope{}, false) != "" || len(PlanSteps(Envelope{})) != 0 {
		t.Error("a plan was drawn without facts")
	}
	var e Envelope
	mustDecode(t, []byte(`{"facts":{"plan":{"steps":[
		{"index":1,"action":"update","resource":{"type":"AWS::ECS::Service","name":"api\u001b[2J"},"operation":"ecs:UpdateService"},
		{"index":2,"action":"read","resource":{"type":"AWS::ECS::Service","name":"api"}}]}}}`), &e)
	box, ascii := PlanTree(e, false), PlanTree(e, true)
	for _, want := range []string{"Plan\n", "1. update AWS::ECS::Service api[2J  (ecs:UpdateService)", "2. read AWS::ECS::Service api"} {
		if !strings.Contains(box, want) || !strings.Contains(ascii, want) {
			t.Errorf("missing %q in:\n%s\n%s", want, box, ascii)
		}
	}
	if !strings.Contains(box, "├─ 1.") || !strings.Contains(box, "└─ 2.") || !strings.Contains(ascii, "|- 1.") || !strings.Contains(ascii, "`- 2.") {
		t.Errorf("branches:\n%s\n%s", box, ascii)
	}
	if strings.Contains(box, "\x1b") {
		t.Error("a control character reached the plan")
	}
}

// A receipt without an exceptions field says the exceptions were not
// reported; only an empty list is "none".
func TestReceiptExceptionsNotReported(t *testing.T) {
	for _, tc := range []struct{ body, want, not string }{
		{`{"receipt":{"id":"r1","outcome":"executed"}}`, "Exceptions: not reported", "Exceptions: none"},
		{`{"receipt":{"id":"r1","outcome":"executed","exceptions":null}}`, "Exceptions: not reported", "Exceptions: none"},
		{`{"receipt":{"id":"r1","outcome":"executed","exceptions":[]}}`, "Exceptions: none", "not reported"},
	} {
		var r Receipt
		mustDecode(t, []byte(tc.body), &r)
		text := strings.Join(ReceiptLines(r), "\n")
		if !strings.Contains(text, tc.want) || strings.Contains(text, tc.not) {
			t.Errorf("%s:\n%s", tc.body, text)
		}
	}
}

// In an East Asian locale go-runewidth counts box-drawing characters as
// two columns by default; the card measures them as one, so it stays
// aligned.
func TestReceiptCardEastAsianLocale(t *testing.T) {
	old := runewidth.DefaultCondition.EastAsianWidth
	runewidth.DefaultCondition.EastAsianWidth = true
	t.Cleanup(func() { runewidth.DefaultCondition.EastAsianWidth = old })
	var r Receipt
	mustDecode(t, []byte(`{"receipt":{"id":"3f2a0000-1111","summary":"Scale api","outcome":"executed","exceptions":[]}}`), &r)
	lines := strings.Split(strings.TrimSuffix(ReceiptCard(r, Rounded), "\n"), "\n")
	for _, l := range lines {
		if utf8.RuneCountInString(l) != utf8.RuneCountInString(lines[0]) {
			t.Fatalf("ragged card:\n%s", strings.Join(lines, "\n"))
		}
	}
}
