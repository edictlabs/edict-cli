package edictcli

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"
)

func TestAgentMode(t *testing.T) {
	isolate(t)
	if agentMode() {
		t.Fatal("agent mode with no marker")
	}
	for _, name := range append([]string{"EDICT_AGENT"}, agentMarkers...) {
		t.Setenv(name, "1")
		if !agentMode() {
			t.Errorf("%s=1 is not agent mode", name)
		}
		t.Setenv("EDICT_INTERACTIVE", "1")
		if agentMode() {
			t.Errorf("EDICT_INTERACTIVE=1 did not override %s", name)
		}
		t.Setenv("EDICT_INTERACTIVE", "")
		t.Setenv(name, "")
	}
	if !plain() {
		t.Setenv("CLAUDECODE", "1")
		if !plain() || interactive(nil, nil, false) {
			t.Error("an agent gets styled or interactive output")
		}
	}
}

// At a terminal, an agent still gets the candidates as JSON, never a
// picker.
func TestAgentAtATerminalGetsCandidates(t *testing.T) {
	isolate(t)
	forceTerminal = true
	t.Cleanup(func() { forceTerminal = false; scanner.src = nil })
	t.Setenv("CODEX_THREAD_ID", "thread-1")
	f := newFakeLane(t)
	signedIn(t, f.URL)
	code, out, _ := runCLI([]string{"status", "--url", f.URL}, "1\n")
	if code != 3 || !strings.Contains(out, `"needs_choice": "envelope_id"`) || strings.Contains(out, "Your changes in progress") {
		t.Fatalf("exit %d, %q", code, out)
	}
}

// fakeTerminal is a terminal nobody types into.
func fakeTerminal(t *testing.T) io.Reader {
	t.Helper()
	forceTerminal = true
	old := promptTimeout
	promptTimeout = 50 * time.Millisecond
	r, w := io.Pipe()
	t.Cleanup(func() {
		forceTerminal, promptTimeout, scanner.src = false, old, nil
		_ = w.Close()
	})
	return r
}

func runWith(stdin io.Reader, args ...string) (int, string, string) {
	var out, errOut bytes.Buffer
	code := Run(args, stdin, &out, &errOut)
	return code, out.String(), errOut.String()
}

// A picker nobody answers prints its choices and exits 3.
func TestUnansweredPickerPrintsTheChoices(t *testing.T) {
	isolate(t)
	stdin := fakeTerminal(t)
	f := newFakeLane(t)
	signedIn(t, f.URL)
	start := time.Now()
	code, out, errOut := runWith(stdin, "status", "--url", f.URL)
	if code != 3 || !strings.Contains(errOut, "no answer") || time.Since(start) > 5*time.Second {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	i := strings.Index(out, "{")
	var doc struct {
		NeedsChoice string            `json:"needs_choice"`
		Candidates  []json.RawMessage `json:"candidates"`
	}
	if i < 0 || json.Unmarshal([]byte(out[i:]), &doc) != nil || doc.NeedsChoice != "envelope_id" || len(doc.Candidates) != 1 {
		t.Fatalf("stdout %q", out)
	}
}

// An unanswered confirmation sends nothing; an unanswered description
// sends nothing.
func TestUnansweredPromptsSendNothing(t *testing.T) {
	isolate(t)
	stdin := fakeTerminal(t)
	f := newFakeLane(t)
	f.extra = laneTools
	signedIn(t, f.URL)
	code, out, _ := runWith(stdin, "undo", "rc-1", "--url", f.URL)
	if code != 3 || !strings.Contains(out, `"needs_choice": "confirmation"`) || lastRaw(f) != "" && strings.Contains(lastRaw(f), "receipt_id") {
		t.Fatalf("undo: exit %d, %q, sent %s", code, out, lastRaw(f))
	}
	code, out, _ = runWith(fakeTerminal(t), "request", "--env", "checkout-prod", "--url", f.URL)
	if code != 3 || !strings.Contains(out, `"needs_choice": "description"`) {
		t.Fatalf("request: exit %d, %q", code, out)
	}
	for _, c := range f.calls {
		if strings.HasPrefix(c, "request_") {
			t.Fatalf("a request was sent: %v", f.calls)
		}
	}
}
