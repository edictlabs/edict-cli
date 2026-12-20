package edictcli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/edictlabs/edict-cli/internal/edictcli/auth"
)

// fakeLane is an Edict MCP endpoint with a few change requests.
type fakeLane struct {
	*httptest.Server
	mu sync.Mutex
	// states is the sequence of states the status tool reports, one per call.
	states []string
	calls  []string
	// raw are the arguments of every call, as sent.
	raw []json.RawMessage
	// extra answers tools the tests add; ok is false to fall through.
	extra func(name string, args map[string]any) (result string, ok bool)
}

func newFakeLane(t *testing.T) *fakeLane {
	t.Helper()
	f := &fakeLane{states: []string{"awaiting_approval"}}
	mux := http.NewServeMux()
	f.Server = httptest.NewServer(mux)
	t.Cleanup(f.Close)
	mux.HandleFunc("POST /api/v1/mcp", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer good" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var req struct {
			ID     int `json:"id"`
			Params struct {
				Name      string         `json:"name"`
				URI       string         `json:"uri"`
				Arguments map[string]any `json:"arguments"`
			} `json:"params"`
		}
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &req)
		var raw struct {
			Params struct {
				Arguments json.RawMessage `json:"arguments"`
			} `json:"params"`
		}
		_ = json.Unmarshal(body, &raw)
		f.mu.Lock()
		f.raw = append(f.raw, raw.Params.Arguments)
		f.calls = append(f.calls, req.Params.Name+req.Params.URI)
		var result string
		if f.extra != nil {
			if r, ok := f.extra(req.Params.Name, req.Params.Arguments); ok {
				f.calls = append(f.calls, "args:"+mustJSON(req.Params.Arguments))
				f.mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":` + itoa(req.ID) + `,"result":` + r + `}`))
				return
			}
		}
		switch {
		case req.Params.URI == "edict://receipts/rc-1":
			result = `{"contents":[{"uri":"x","mimeType":"application/json","text":"{\"receipt\":{\"id\":\"rc-1\",\"summary\":\"Scale api\",\"outcome\":\"executed\",\"exceptions\":[]}}"}]}`
		case req.Params.Name == "status":
			st := f.states[0]
			if len(f.states) > 1 {
				f.states = f.states[1:]
			}
			doc := map[string]any{"envelope_id": req.Params.Arguments["envelope_id"], "state": st, "summary": "Scale api",
				"approval_url": f.URL + "/approve", "waiting_on": []any{}, "next_step": "Show the approval link to the user."}
			if st == "executed" {
				doc["receipt_id"] = "rc-1"
			}
			result = toolResult(doc, false)
		case req.Params.Name == "list_pending":
			result = toolResult(map[string]any{"items": []any{map[string]any{"envelope_id": "env-1", "state": "awaiting_approval",
				"summary": "Scale api", "approval_url": f.URL + "/approve", "waiting_on": []any{}, "next_step": "x"}}}, false)
		case req.Params.Name == "list_environments":
			result = toolResult(map[string]any{"items": []any{
				map[string]any{"id": "id-1", "name": "checkout-prod", "status": "active", "region": "ap-south-1"},
				map[string]any{"id": "id-2", "name": "shared", "status": "active", "region": "us-east-1"},
				map[string]any{"id": "id-3", "name": "Shared", "status": "active", "region": "eu-west-1"},
			}}, false)
		default:
			result = toolResult(map[string]any{"code": "not_found", "detail": "No such change.", "remedy": "Check the id."}, true)
		}
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":` + itoa(req.ID) + `,"result":` + result + `}`))
	})
	mux.HandleFunc("GET /api/v1/envelopes", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer good" || r.URL.Query().Get("filter") != "requested_by_me" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"items":[{"id":"env-9","state":"executed","created_at":"2026-12-01T10:00:00Z",
			"facts":{"plan":{"summary":"Scale api"}},"links":{"receipt_id":"rc-1"}},{"id":"env-8","state":"refused","links":{}}]}`))
	})
	return f
}

func toolResult(v any, isError bool) string {
	b, _ := json.Marshal(v)
	out, _ := json.Marshal(map[string]any{"content": []any{map[string]string{"type": "text", "text": string(b)}},
		"structuredContent": json.RawMessage(b), "isError": isError})
	return string(out)
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

// signedIn stores a valid sign-in for origin.
func signedIn(t *testing.T, origin string) {
	t.Helper()
	kc := useMemStore(t)
	if err := auth.Save(kc, auth.Record{Origin: origin, ClientID: "c", AccessToken: "good", AccessExpires: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
}

func TestStatusNeedsChoiceWithoutTerminal(t *testing.T) {
	isolate(t)
	f := newFakeLane(t)
	signedIn(t, f.URL)
	code, out, _ := runCLI([]string{"status", "--url", f.URL}, "")
	var doc struct {
		NeedsChoice string `json:"needs_choice"`
		Candidates  []struct {
			EnvelopeID string `json:"envelope_id"`
		} `json:"candidates"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil || code != 3 || doc.NeedsChoice != "envelope_id" || doc.Candidates[0].EnvelopeID != "env-1" {
		t.Fatalf("exit %d, %q, %v", code, out, err)
	}
}

func TestStatusJSONIsTheServerDocument(t *testing.T) {
	isolate(t)
	f := newFakeLane(t)
	signedIn(t, f.URL)
	code, out, _ := runCLI([]string{"status", "env-1", "--json", "--url", f.URL}, "")
	var doc map[string]any
	if err := json.Unmarshal([]byte(out), &doc); err != nil || code != 4 || doc["approval_url"] != f.URL+"/approve" ||
		doc["next_step"] != "Show the approval link to the user." {
		t.Fatalf("exit %d, %q, %v", code, out, err)
	}
}

func TestStatusWaitFollowsToTheEnd(t *testing.T) {
	isolate(t)
	pollEvery = time.Millisecond
	t.Cleanup(func() { pollEvery = 2 * time.Second })
	f := newFakeLane(t)
	f.states = []string{"awaiting_approval", "executing", "executed"}
	signedIn(t, f.URL)
	code, out, _ := runCLI([]string{"status", "--wait", "env-1", "--json", "--url", f.URL}, "")
	if code != 0 || !strings.Contains(out, `"receipt_id":"rc-1"`) {
		t.Fatalf("exit %d, %q", code, out)
	}
	f.states = []string{"executing"}
	code, out, _ = runCLI([]string{"status", "env-1", "--wait", "--timeout", "20ms", "--url", f.URL}, "")
	if code != 4 || !strings.Contains(out, ".. running") {
		t.Fatalf("timeout: exit %d, %q", code, out)
	}
}

func TestStatusInTerminalPicksFollowsAndShowsReceipt(t *testing.T) {
	isolate(t)
	forceTerminal = true
	pollEvery = time.Millisecond
	t.Cleanup(func() { forceTerminal = false; pollEvery = 2 * time.Second; scanner.src = nil })
	f := newFakeLane(t)
	f.states = []string{"awaiting_approval", "executing", "executed"}
	signedIn(t, f.URL)
	code, out, _ := runCLI([]string{"status", "--url", f.URL}, "scale\n1\n")
	for _, want := range []string{"Your changes in progress:", `(matching "scale")`, "Change env-1  .. waiting for approval",
		".. running", "ok done", "Receipt rc-1"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if code != 0 {
		t.Errorf("exit %d", code)
	}
}

func TestStatusProblemAndSignedOut(t *testing.T) {
	isolate(t)
	f := newFakeLane(t)
	signedIn(t, f.URL)
	f.states = []string{"awaiting_approval"}
	if code, _, errOut := runCLI([]string{"status", "--url", f.URL, "env-1", "extra"}, ""); code != 1 || !strings.Contains(errOut, "unexpected argument") {
		t.Errorf("extra arg: %d %q", code, errOut)
	}
	useMemStore(t)
	if code, _, errOut := runCLI([]string{"status", "env-1", "--url", f.URL}, ""); code != 7 || !strings.Contains(errOut, "edict login") {
		t.Errorf("signed out: %d %q", code, errOut)
	}
}

func TestPending(t *testing.T) {
	isolate(t)
	f := newFakeLane(t)
	signedIn(t, f.URL)
	code, out, _ := runCLI([]string{"pending", "--url", f.URL}, "")
	if code != 0 || !strings.Contains(out, "env-1") || !strings.Contains(out, f.URL+"/approve") || !strings.Contains(out, "passkey") {
		t.Fatalf("exit %d, %q", code, out)
	}
}

func TestReceipt(t *testing.T) {
	isolate(t)
	f := newFakeLane(t)
	signedIn(t, f.URL)
	code, out, _ := runCLI([]string{"receipt", "--url", f.URL}, "")
	if code != 3 || !strings.Contains(out, `"receipt_id": "rc-1"`) || strings.Contains(out, "env-8") {
		t.Fatalf("no id: exit %d, %q", code, out)
	}
	code, out, _ = runCLI([]string{"receipt", "rc-1", "--url", f.URL}, "")
	if code != 0 || !strings.Contains(out, "+- Receipt rc-1 ") || !strings.Contains(out, "Scale api") {
		t.Fatalf("card: exit %d, %q", code, out)
	}
	code, out, _ = runCLI([]string{"receipt", "rc-1", "--json", "--url", f.URL}, "")
	if code != 0 || !strings.HasPrefix(out, `{"receipt"`) {
		t.Fatalf("json: exit %d, %q", code, out)
	}
	if code, _, _ := runCLI([]string{"receipt", "../x", "--url", f.URL}, ""); code != 1 {
		t.Errorf("path in id: exit %d", code)
	}
}

func TestEnvironmentsByName(t *testing.T) {
	isolate(t)
	f := newFakeLane(t)
	signedIn(t, f.URL)
	code, out, _ := runCLI([]string{"environments", "--url", f.URL}, "")
	if code != 0 || !strings.Contains(out, "checkout-prod") || !strings.HasPrefix(out, "NAME") {
		t.Fatalf("list: exit %d, %q", code, out)
	}
	code, out, _ = runCLI([]string{"environments", "CHECKOUT-PROD", "--json", "--url", f.URL}, "")
	if code != 0 || !strings.Contains(out, `"id":"id-1"`) {
		t.Fatalf("by name: exit %d, %q", code, out)
	}
	code, out, _ = runCLI([]string{"environments", "shared", "--url", f.URL}, "")
	if code != 3 || !strings.Contains(out, "id-2") || !strings.Contains(out, "id-3") || strings.Contains(out, "id-1") {
		t.Fatalf("ambiguous: exit %d, %q", code, out)
	}
	forceTerminal = true
	t.Cleanup(func() { forceTerminal = false; scanner.src = nil })
	code, out, _ = runCLI([]string{"environments", "shared", "--url", f.URL}, "2\n")
	if code != 0 || !strings.Contains(out, "More than one environment") || !strings.Contains(out, "eu-west-1") {
		t.Fatalf("picker: exit %d, %q", code, out)
	}
}
