package edictcli

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/edictlabs/edict-cli/internal/edictcli/lane"
	"github.com/edictlabs/edict-cli/internal/edictcli/tui"
)

// checkLinks, which also feeds the live status view, keeps only cleaned
// links on the origin.
func TestCheckLinksKeepsOnlyOriginLinks(t *testing.T) {
	const origin = "https://edict.example"
	s, notes := checkLinks(lane.Status{State: "awaiting_approval", ApprovalURL: "https://e.example/approve/1",
		Pause: &lane.Pause{OperatorURL: origin + "/ops/\u202e1"}}, origin)
	if s.ApprovalURL != "" || s.Pause.OperatorURL != "" || !strings.Contains(notes, "approval link") || !strings.Contains(notes, "operator link") {
		t.Fatalf("off-origin: %+v %+v %q", s, s.Pause, notes)
	}
	s, notes = checkLinks(lane.Status{State: "awaiting_approval", ApprovalURL: origin + "/approve/1"}, origin)
	if s.ApprovalURL != origin+"/approve/1" || notes != "" {
		t.Fatalf("on-origin: %+v %q", s, notes)
	}
}

// hostile is server text that tries to clear the screen, recolour, ring
// the bell and reverse what a person reads.
const hostile = "\x1b[2J\x1b[31mevil\u202Edesrever\u2066x\u2069\x07\u009b"

func hostileJSON(s string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\x1b", `\u001b`, "\x07", `\u0007`,
		"\u202E", `\u202E`, "\u2066", `\u2066`, "\u2069", `\u2069`, "\u009b", `\u009b`).Replace(s)
}

func noHostileText(t *testing.T, where, text string) {
	t.Helper()
	for _, bad := range []string{"\x1b", "\u202E", "\u2066", "\u2069", "\x07", "\u009b"} {
		if strings.Contains(text, bad) {
			t.Errorf("%s printed %q: %q", where, bad, text)
		}
	}
	if !strings.Contains(text, "evil") {
		t.Errorf("%s lost the text: %q", where, text)
	}
}

// Server text reaches the terminal cleaned in the undo picker, the pending
// list and the request reply.
func TestServerTextIsCleanedForRequestsAndUndo(t *testing.T) {
	isolate(t)
	forceTerminal = true
	t.Cleanup(func() { forceTerminal = false; scanner.src = nil })
	mux := http.NewServeMux()
	s := httptest.NewServer(mux)
	t.Cleanup(s.Close)
	mux.HandleFunc("GET /api/v1/envelopes", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"items":[{"id":"env-9","state":"executed","created_at":"2026-12-01T10:00:00Z",
			"facts":{"plan":{"summary":"` + hostileJSON(hostile) + `"}},"links":{"receipt_id":"rc-1"}}]}`))
	})
	status := map[string]any{"envelope_id": envID + hostile, "state": "awaiting_approval", "summary": hostile,
		"approval_url": s.URL + "/approve/" + envID, "waiting_on": []any{}, "next_step": hostile,
		"undo": map[string]any{"available": true, "summary": hostile}}
	mux.HandleFunc("POST /api/v1/mcp", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":` + toolResult(map[string]any{"items": []any{status}}, false) + `}`))
	})
	signedIn(t, s.URL)
	_, out, errOut := runCLI([]string{"undo", "--url", s.URL}, "\n")
	noHostileText(t, "undo picker", out+errOut)
	_, out, errOut = runCLI([]string{"pending", "--url", s.URL}, "")
	noHostileText(t, "pending", out+errOut)

	mux2 := http.NewServeMux()
	s2 := httptest.NewServer(mux2)
	t.Cleanup(s2.Close)
	mux2.HandleFunc("POST /api/v1/mcp", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":` + toolResult(status, false) + `}`))
	})
	signedIn(t, s2.URL)
	_, out, errOut = runCLI([]string{"request", "--env", envID, "--url", s2.URL, "scale"}, "")
	noHostileText(t, "request", out+errOut)
}

// The live view stops at the timeout and ends as the plain path does: the
// latest status and the waiting exit code, not "Stopped watching".
func TestFollowLiveStopsAtTimeout(t *testing.T) {
	isolate(t)
	old := pollEvery
	pollEvery = 10 * time.Millisecond
	t.Cleanup(func() { pollEvery = old })
	f := newFakeLane(t)
	f.extra = func(name string, _ map[string]any) (string, bool) {
		if name == "status" {
			return toolResult(map[string]any{"envelope_id": envID, "state": "awaiting_approval", "summary": "Scale api"}, false), true
		}
		return "", false
	}
	signedIn(t, f.URL)
	c := newMCPClient(f.URL)
	var out, errOut strings.Builder
	start := time.Now()
	code := followLive(context.Background(), c, envID, f.URL, 150*time.Millisecond, strings.NewReader(""), &out, tui.NewTheme(true), &errOut)
	if code != lane.ExitWaiting || time.Since(start) > 10*time.Second || strings.Contains(out.String(), "Stopped watching") ||
		strings.Count(out.String(), "Scale api") < 2 {
		t.Fatalf("exit %d after %s:\n%s\n%s", code, time.Since(start), out.String(), errOut.String())
	}
}
