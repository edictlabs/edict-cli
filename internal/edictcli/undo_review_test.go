package edictcli

import (
	"strings"
	"testing"
)

// A status that cannot be read is reported as unknown, never as "no undo".
func TestUndoCandidateWithUnreadableStatus(t *testing.T) {
	isolate(t)
	f := newFakeLane(t)
	f.extra = func(name string, _ map[string]any) (string, bool) {
		if name == "status" {
			return toolResult(map[string]string{"code": "internal_error", "detail": "try later"}, true), true
		}
		return "", false
	}
	signedIn(t, f.URL)
	code, out, _ := runCLI([]string{"undo", "--url", f.URL}, "")
	if code != 3 || !strings.Contains(out, "could not read whether this change can be undone") || strings.Contains(out, "has no undo") {
		t.Fatalf("exit %d, %q", code, out)
	}
}

// A readable status without an undo is reported as no_undo, apart from an
// unreadable one.
func TestUndoCandidateWithoutUndo(t *testing.T) {
	isolate(t)
	f := newFakeLane(t)
	f.extra = func(name string, _ map[string]any) (string, bool) {
		if name == "status" {
			return toolResult(map[string]any{"envelope_id": envID, "state": "executed"}, false), true
		}
		return "", false
	}
	signedIn(t, f.URL)
	code, out, _ := runCLI([]string{"undo", "--url", f.URL}, "")
	if code != 3 || !strings.Contains(out, `"no_undo": "this change has no undo"`) || strings.Contains(out, "undo_unknown") {
		t.Fatalf("exit %d, %q", code, out)
	}
}

// A change Edict says cannot be undone stays disabled in the picker even
// when Edict gives no reason.
func TestUndoPickerDisablesWithoutReason(t *testing.T) {
	isolate(t)
	forceTerminal = true
	t.Cleanup(func() { forceTerminal = false; scanner.src = nil })
	f := newFakeLane(t)
	f.extra = func(name string, _ map[string]any) (string, bool) {
		if name == "status" {
			return toolResult(map[string]any{"envelope_id": envID, "state": "executed",
				"undo": map[string]any{"available": false, "reason": "\u202e"}}, false), true
		}
		return "", false
	}
	signedIn(t, f.URL)
	before := len(f.calls)
	code, out, _ := runCLI([]string{"undo", "--url", f.URL}, "1\n\n")
	if code != 0 || !strings.Contains(out, "cannot choose: this change cannot be undone") ||
		!strings.Contains(out, "That one cannot be chosen") || !strings.Contains(out, "Nothing chosen.") {
		t.Fatalf("exit %d, %q", code, out)
	}
	for _, c := range f.calls[before:] {
		if strings.Contains(c, "request_undo") {
			t.Fatalf("sent an undo: %s", c)
		}
	}
}
