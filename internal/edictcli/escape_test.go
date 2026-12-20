package edictcli

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// payload is server text that tries to clear the screen, recolour and
// reorder what a person reads.
const payload = "\x1b[2J\x1b[31mevil\u202Edesrever\x07"

// Text from Edict reaches the terminal cleaned in pickers and lists.
func TestServerTextIsCleanedInPickers(t *testing.T) {
	isolate(t)
	forceTerminal = true
	t.Cleanup(func() { forceTerminal = false; scanner.src = nil })
	mux := http.NewServeMux()
	s := httptest.NewServer(mux)
	t.Cleanup(s.Close)
	mux.HandleFunc("GET /api/v1/envelopes", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"items":[{"id":"env-9","state":"executed","created_at":"2026-12-01T10:00:00Z",
			"facts":{"plan":{"summary":"` + jsonEscape(payload) + `"}},"links":{"receipt_id":"rc-1"}}]}`))
	})
	mux.HandleFunc("POST /api/v1/mcp", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":` + toolResult(map[string]any{
			"envelope_id": "env-9", "state": "executed", "summary": payload, "waiting_on": []any{}, "next_step": payload,
			"undo": map[string]any{"available": true, "summary": payload}}, false) + `}`))
	})
	signedIn(t, s.URL)
	for _, args := range [][]string{{"undo"}, {"receipt"}} {
		_, out, errOut := runCLI(append(args, "--url", s.URL), "\n")
		for _, bad := range []string{"\x1b", "\u202E", "\x07"} {
			if strings.Contains(out+errOut, bad) {
				t.Errorf("%v printed %q: %q", args, bad, out+errOut)
			}
		}
		if !strings.Contains(out, "evil") {
			t.Errorf("%v lost the text: %q", args, out)
		}
	}
}

func jsonEscape(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\x1b", `\u001b`, "\x07", `\u0007`, "\u202E", `\u202E`)
	return r.Replace(s)
}
