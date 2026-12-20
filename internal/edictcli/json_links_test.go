package edictcli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// linkServer answers every tool with a status whose approval and operator
// links point at host, list_pending with that status as its one item, and
// a receipt read with a document that carries the same approval link.
func linkServer(t *testing.T, host func(origin string) string) *httptest.Server {
	t.Helper()
	var s *httptest.Server
	s = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method string `json:"method"`
			Params struct {
				Name string `json:"name"`
			} `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		h := host(s.URL)
		status := map[string]any{"envelope_id": envID, "state": "awaiting_approval", "summary": "Scale api",
			"approval_url": h + "/approve/" + envID, "waiting_on": []any{}, "next_step": "Approve it.",
			"pause": map[string]any{"reason": "needs an operator", "operator_url": h + "/ops/" + envID}}
		var result string
		switch {
		case req.Method == "resources/read":
			doc := mustJSON(map[string]any{"receipt": map[string]any{"id": "rc-1", "outcome": "executed", "approval_url": h + "/approve/" + envID}})
			result = mustJSON(map[string]any{"contents": []any{map[string]string{"uri": "x", "mimeType": "application/json", "text": doc}}})
		case req.Params.Name == "list_pending":
			result = toolResult(map[string]any{"items": []any{status}}, false)
		default:
			result = toolResult(status, false)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":` + result + `}`))
	}))
	t.Cleanup(s.Close)
	return s
}

// --json applies the same origin rule as text output: links on the
// configured origin are kept, others are left out and link_withheld names
// the origin.
func TestJSONLinksFollowTheOriginRule(t *testing.T) {
	commands := [][]string{
		{"request", "--env", envID, "scale"},
		{"undo", "rc-1"},
		{"status", envID},
		{"pending"},
		{"receipt", "rc-1"},
		{"open", envID, "--no-browser"},
	}
	for _, off := range []bool{false, true} {
		isolate(t)
		s := linkServer(t, func(origin string) string {
			if off {
				return "https://e.example"
			}
			return origin
		})
		signedIn(t, s.URL)
		for _, args := range commands {
			_, out, errOut := runCLI(append(args, "--json", "--url", s.URL), "")
			var doc any
			if err := json.Unmarshal([]byte(out), &doc); err != nil {
				t.Fatalf("%v off=%v: not JSON: %q %q", args, off, out, errOut)
			}
			withheld := strings.Contains(out, `"link_withheld":"the `)
			switch {
			case off && (strings.Contains(out, "e.example") || !withheld || !strings.Contains(out, "is not on "+s.URL)):
				t.Errorf("%v off-origin: %s", args, out)
			case !off && (withheld || !strings.Contains(out, s.URL+"/")):
				t.Errorf("%v on-origin: %s", args, out)
			}
		}
	}
}

// serverJSON records a withheld link on the nearest object with an
// envelope_id and leaves a document with nothing withheld byte for byte.
func TestServerJSONPlacesTheReason(t *testing.T) {
	const origin = "https://edict.example"
	raw := []byte(`{"items":[{"envelope_id":"a","n":1.50,"pause":{"operator_url":"https://e.example/x"}},{"envelope_id":"b","approval_url":"` + origin + `/approve/b"}]}`)
	out, err := serverJSON(raw, origin)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"items":[{"envelope_id":"a","link_withheld":"the operator_url Edict sent is not on https://edict.example","n":1.50,"pause":{}},{"approval_url":"https://edict.example/approve/b","envelope_id":"b"}]}`
	if string(out) != want {
		t.Fatalf("got  %s\nwant %s", out, want)
	}
	clean := []byte(`{"envelope_id":"b", "approval_url":"` + origin + `/approve/b"}`)
	if out, err := serverJSON(clean, origin); err != nil || string(out) != string(clean) {
		t.Fatalf("unchanged document rewritten: %s %v", out, err)
	}
}
