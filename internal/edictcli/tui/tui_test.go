package tui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/edictlabs/edict-cli/internal/edictcli/lane"
)

func press(s string) tea.KeyPressMsg {
	switch s {
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	case "down":
		return tea.KeyPressMsg{Code: tea.KeyDown}
	case "esc":
		return tea.KeyPressMsg{Code: tea.KeyEscape}
	}
	r := []rune(s)[0]
	return tea.KeyPressMsg{Code: r, Text: s}
}

// settle runs the commands an update returned, feeding their messages
// back, the way the program would. Commands that wait on a timer are left
// out after a short wait.
func settle(m tea.Model, cmd tea.Cmd) tea.Model {
	queue := []tea.Cmd{cmd}
	for i := 0; i < 50 && len(queue) > 0; i++ {
		c := queue[0]
		queue = queue[1:]
		if c == nil {
			continue
		}
		ch := make(chan tea.Msg, 1)
		go func() { ch <- c() }()
		var msg tea.Msg
		select {
		case msg = <-ch:
		case <-time.After(50 * time.Millisecond):
			continue
		}
		switch msg := msg.(type) {
		case tea.BatchMsg:
			queue = append(queue, msg...)
			continue
		case tea.QuitMsg, nil:
			continue
		default:
			var next tea.Cmd
			m, next = m.Update(msg)
			queue = append(queue, next)
		}
	}
	return m
}

func send(m tea.Model, keys ...string) tea.Model {
	for _, k := range keys {
		var cmd tea.Cmd
		m, cmd = m.Update(press(k))
		m = settle(m, cmd)
	}
	return m
}

func TestPickerChoosesAndRefusesDisabled(t *testing.T) {
	items := []Item{{Title: "scale api"}, {Title: "delete bucket", Disabled: "the bucket is gone"}, {Title: "rotate keys"}}
	m := send(newPicker("Undo which?", items, time.Minute), "down", "enter")
	p := m.(pickerModel)
	if p.done || p.chosen != -1 {
		t.Fatalf("a disabled item was chosen: %+v", p.chosen)
	}
	if !strings.Contains(p.View().Content, "Cannot choose this one: the bucket is gone") {
		t.Errorf("no reason shown:\n%s", p.View().Content)
	}
	if !strings.Contains(p.View().Content, "unavailable: the bucket is gone") {
		t.Errorf("disabled row not marked in words:\n%s", p.View().Content)
	}
	p = send(p, "down", "enter").(pickerModel)
	if !p.done || p.chosen != 2 || !strings.Contains(p.View().Content, "Undo which? rotate keys") {
		t.Fatalf("chosen %d, done %v, view %q", p.chosen, p.done, p.View().Content)
	}
}

func TestPickerFilters(t *testing.T) {
	items := []Item{{Title: "checkout-prod"}, {Title: "shared"}, {Title: "checkout-dev"}}
	p := send(newPicker("Which environment?", items, time.Minute), "/", "d", "e", "v", "enter", "enter").(pickerModel)
	if !p.done || p.chosen != 2 {
		t.Fatalf("chosen %d, done %v", p.chosen, p.done)
	}
}

func TestPickerQuitAndHelp(t *testing.T) {
	m := newPicker("Pick", []Item{{Title: "a"}}, time.Minute)
	if v := m.View().Content; !strings.Contains(v, "filter") || !strings.Contains(v, "quit") {
		t.Errorf("no help line from the key bindings:\n%s", v)
	}
	p := send(m, "esc").(pickerModel)
	if !p.done || p.chosen != -1 || !strings.Contains(p.View().Content, "nothing chosen") {
		t.Fatalf("esc: %+v", p.chosen)
	}
}

func TestPickRunsInline(t *testing.T) {
	var out bytes.Buffer
	i, err := Pick(strings.NewReader("j\r"), &out, "Pick", []Item{{Title: "first"}, {Title: "second"}}, time.Minute)
	if err != nil || i != 1 {
		t.Fatalf("Pick = %d, %v", i, err)
	}
	if strings.Contains(out.String(), "\x1b[?1049h") {
		t.Error("the picker switched to the alternate screen")
	}
}

func TestSpinRunsWorkOnce(t *testing.T) {
	var out bytes.Buffer
	n := 0
	err := Spin(&out, "Planning", func() { n++; time.Sleep(20 * time.Millisecond) }, func() { t.Error("cancelled") })
	if n != 1 || errors.Is(err, ErrInterrupted) {
		t.Fatalf("work ran %d times, %v", n, err)
	}
}

// When the spinner cannot run, the work still runs once, nothing is
// cancelled, and Spin returns the spinner's error.
func TestSpinFallsBackWhenTheSpinnerFails(t *testing.T) {
	var out bytes.Buffer
	n := 0
	err := spin(&out, "Planning", func() { n++ }, func() { t.Error("cancelled") }, func(p *tea.Program) { p.Kill() })
	if err == nil || errors.Is(err, ErrInterrupted) || n != 1 {
		t.Fatalf("err %v, work ran %d times", err, n)
	}
}

// Ctrl+C stops the spinner, cancels the work and returns ErrInterrupted
// once the work has returned.
func TestSpinInterrupted(t *testing.T) {
	var out bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stopped := false
	err := spin(&out, "Planning", func() { <-ctx.Done(); stopped = true }, cancel, func(p *tea.Program) {
		go func() { time.Sleep(50 * time.Millisecond); p.Send(tea.InterruptMsg{}) }()
	})
	if !errors.Is(err, ErrInterrupted) || !stopped {
		t.Fatalf("err %v, work stopped %v", err, stopped)
	}
}

func TestAsk(t *testing.T) {
	m := newAsk("Describe the change:", "", time.Minute)
	for _, r := range "scale it" {
		var cmd tea.Cmd
		var next tea.Model
		next, cmd = m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
		m = settle(next, cmd).(askModel)
	}
	next, _ := m.Update(press("enter"))
	a := next.(askModel)
	if !a.done || a.input.Value() != "scale it" {
		t.Fatalf("value %q, done %v", a.input.Value(), a.done)
	}
	next, _ = newAsk("x", "", time.Minute).Update(press("esc"))
	if next.(askModel).input.Value() != "" {
		t.Error("esc kept the text")
	}
}

func status(js string) lane.Status {
	var s lane.Status
	if err := json.Unmarshal([]byte(js), &s); err != nil {
		panic(err)
	}
	return s
}

func TestPhase(t *testing.T) {
	waiting := status(`{"state":"awaiting_approval","approvals":{"received":1,"required":2}}`)
	if Phase(waiting) <= Phase(status(`{"state":"awaiting_approval"}`)) || Phase(waiting) >= Phase(status(`{"state":"approved"}`)) {
		t.Errorf("approvals do not move the bar: %v", Phase(waiting))
	}
	if Phase(status(`{"state":"executing"}`)) >= Phase(status(`{"state":"executed"}`)) {
		t.Error("running is not before done")
	}
}

func TestFollowModel(t *testing.T) {
	exp := time.Now().Add(10 * time.Minute)
	first := lane.Status{EnvelopeID: "e1", State: "awaiting_approval", Summary: "Scale api", ExpiresAt: &exp,
		ApprovalURL: "https://e.example/approve/e1", Approvals: &lane.Approvals{Received: 1, Required: 2}}
	m := newFollow(context.Background(), first, nil, time.Millisecond, NewTheme(true))
	v := m.View().Content
	for _, want := range []string{"waiting for approval", "Approvals: 1 of 2", "Approval window ends in", "Approve in the web app: https://e.example/approve/e1", "stop watching"} {
		if !strings.Contains(v, want) {
			t.Errorf("live view lacks %q:\n%s", want, v)
		}
	}
	next, cmd := m.Update(statusMsg{s: lane.Status{EnvelopeID: "e1", State: "executing"}})
	f := next.(followModel)
	if cmd == nil || f.expiry != nil || !strings.Contains(f.View().Content, ".. running") {
		t.Fatalf("running: %+v\n%s", f.status, f.View().Content)
	}
	next, _ = f.Update(statusMsg{s: lane.Status{EnvelopeID: "e1", State: "executed"}})
	if f = next.(followModel); f.View().Content != "" {
		t.Errorf("finished view left on screen: %q", f.View().Content)
	}
	next, _ = newFollow(context.Background(), first, nil, time.Millisecond, NewTheme(true)).Update(press("q"))
	if !next.(followModel).stopped {
		t.Error("q did not stop watching")
	}
}

func TestFollowRunsToTheEnd(t *testing.T) {
	var mu sync.Mutex
	states := []string{"approved", "executing", "executed"}
	fetch := func(context.Context) (lane.Status, error) {
		mu.Lock()
		defer mu.Unlock()
		s := lane.Status{EnvelopeID: "e1", State: states[0]}
		if len(states) > 1 {
			states = states[1:]
		}
		return s, nil
	}
	var out bytes.Buffer
	final, stopped, err := Follow(context.Background(), strings.NewReader(""), &out,
		lane.Status{EnvelopeID: "e1", State: "awaiting_approval"}, fetch, time.Millisecond, NewTheme(false))
	if err != nil || stopped || final.State != "executed" {
		t.Fatalf("final %q, stopped %v, err %v", final.State, stopped, err)
	}
	if !strings.Contains(out.String(), "ok done") || strings.Contains(out.String(), "\x1b[?1049h") {
		t.Errorf("output:\n%q", out.String())
	}
	_, _, err = Follow(context.Background(), strings.NewReader(""), &out, lane.Status{State: "executing"},
		func(context.Context) (lane.Status, error) { return lane.Status{}, errors.New("offline") }, time.Millisecond, NewTheme(false))
	if err == nil || err.Error() != "offline" {
		t.Errorf("fetch error: %v", err)
	}
}

func TestCards(t *testing.T) {
	var r lane.Receipt
	mustUnmarshal(t, []byte(`{"receipt":{"id":"3f2a0000-1111","summary":"Scale api","outcome":"executed","exceptions":[{"summary":"self-approved"}]}}`), &r)
	round := ReceiptCard(r, NewTheme(true), false)
	ascii := ReceiptCard(r, NewTheme(true), true)
	for _, want := range []string{"Receipt 3f2a0000", "ok done", "Scale api", "!! Exception: self-approved"} {
		if !strings.Contains(round, want) || !strings.Contains(ascii, want) {
			t.Errorf("card lacks %q", want)
		}
	}
	if !strings.Contains(round, "╭") || !strings.Contains(ascii, "+-") || strings.ContainsAny(ascii, "╭│╯") {
		t.Errorf("borders:\n%s\n%s", round, ascii)
	}
	var plainOut bytes.Buffer
	if err := Print(&plainOut, round); err != nil || strings.Contains(plainOut.String(), "\x1b[") {
		t.Errorf("styling reached output that is not a terminal: %q", plainOut.String())
	}

	var e lane.Envelope
	mustUnmarshal(t, []byte(`{"facts":{"plan":{"steps":[{"index":1,"action":"update","resource":{"type":"AWS::ECS::Service","name":"api"}},
		{"index":2,"action":"read","resource":{"type":"AWS::ECS::Service","name":"api"}}]}}}`), &e)
	tree := PlanTree(e, NewTheme(true), false)
	if !strings.Contains(tree, "Plan") || !strings.Contains(tree, "1. update AWS::ECS::Service api") || !strings.Contains(tree, "└") {
		t.Errorf("tree:\n%s", tree)
	}
	asciiTree := PlanTree(e, NewTheme(true), true)
	if !strings.Contains(asciiTree, "|-") || !strings.Contains(asciiTree, "`-") || !strings.Contains(asciiTree, "2. read") || strings.ContainsAny(asciiTree, "├└─│") {
		t.Errorf("ASCII tree:\n%s", asciiTree)
	}
	if PlanTree(lane.Envelope{}, NewTheme(true), false) != "" {
		t.Error("a plan was drawn without steps")
	}
}

func mustUnmarshal(t *testing.T, b []byte, v any) {
	t.Helper()
	if err := json.Unmarshal(b, v); err != nil {
		t.Fatal(err)
	}
}

// Server text in a picker row reaches the screen cleaned: the status for a
// disabled row and the line left in the scrollback.
func TestPickerCleansServerText(t *testing.T) {
	const bad = "\x1b[2J\x07\u202e\u009b"
	m := tea.Model(newPicker("Pick", []Item{{Title: "off" + bad, Disabled: "gone" + bad}, {Title: "on" + bad}}, time.Minute))
	m = send(m, "enter")
	if v := m.View().Content; !strings.Contains(v, "Cannot choose this one: gone") || strings.ContainsAny(v, "\x07\u202e\u009b") {
		t.Fatalf("disabled status: %q", v)
	}
	p := send(m, "down", "enter").(pickerModel)
	if v := p.View().Content; v != "Pick on[2J\n" {
		t.Fatalf("scrollback line: %q", v)
	}
}
