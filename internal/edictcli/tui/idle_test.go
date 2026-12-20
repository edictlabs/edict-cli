package tui

import (
	"bytes"
	"errors"
	"io"
	"testing"
	"time"
)

// A picker with no keypress for the whole wait gives up.
func TestPickerGivesUpWhenNobodyAnswers(t *testing.T) {
	m := newPicker("Pick", []Item{{Title: "a"}}, time.Hour)
	next, cmd := m.Update(idleMsg{})
	if p := next.(pickerModel); p.done || cmd == nil {
		t.Fatal("gave up before the wait was over")
	}
	m.idle.last = time.Now().Add(-2 * time.Hour)
	next, _ = m.Update(idleMsg{})
	if p := next.(pickerModel); !p.done || !p.idle.timedOut || p.chosen != -1 {
		t.Fatalf("did not give up: %+v", p.idle)
	}
	// A keypress starts the wait again.
	m = newPicker("Pick", []Item{{Title: "a"}}, time.Hour)
	m.idle.last = time.Now().Add(-2 * time.Hour)
	next, _ = m.Update(press("down"))
	next, _ = next.(pickerModel).Update(idleMsg{})
	if next.(pickerModel).done {
		t.Fatal("gave up right after a keypress")
	}
}

// Over a terminal nobody types into, Pick and Ask return ErrNoAnswer.
func TestPickAndAskOverASilentTerminal(t *testing.T) {
	r, w := io.Pipe()
	defer func() { _ = w.Close() }()
	var out bytes.Buffer
	if i, err := Pick(r, &out, "Pick", []Item{{Title: "a"}}, 100*time.Millisecond); !errors.Is(err, ErrNoAnswer) || i != -1 {
		t.Fatalf("Pick = %d, %v", i, err)
	}
	r2, w2 := io.Pipe()
	defer func() { _ = w2.Close() }()
	if s, err := Ask(r2, &out, "Describe:", "", 100*time.Millisecond); !errors.Is(err, ErrNoAnswer) || s != "" {
		t.Fatalf("Ask = %q, %v", s, err)
	}
}
