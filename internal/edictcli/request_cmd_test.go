package edictcli

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
)

const envID = "11111111-2222-3333-4444-555555555555"

// laneTools answers request_change, request_undo and explain.
func laneTools(name string, args map[string]any) (string, bool) {
	switch name {
	case "request_change", "request_undo":
		state := "awaiting_approval"
		if args["receipt_id"] == "rc-refuse" {
			state = "refused"
		}
		doc := map[string]any{"envelope_id": envID, "disposition": "created", "state": state, "summary": "Scale api to 4",
			"approval_url": "https://e.example/approve/" + envID, "waiting_on": []any{map[string]string{"display_name": "Ana"}},
			"next_step": "Show the approval link to the user."}
		if state == "refused" {
			doc["refusal"] = map[string]string{"code": "forbidden", "detail": "Undo is off.", "rule": "undo.off", "remedy": "Ask an admin."}
		}
		return toolResult(doc, false), true
	case "explain":
		return toolResult(map[string]any{"facts": map[string]any{"plan": map[string]any{"steps": []any{
			map[string]any{"index": 1, "action": "update", "resource": map[string]string{"type": "AWS::ECS::Service", "name": "api"}, "operation": "ecs:UpdateService"},
		}}}}, false), true
	case "status":
		if args["envelope_id"] == "env-9" {
			return toolResult(map[string]any{"envelope_id": "env-9", "state": "executed", "summary": "Scale api",
				"undo": map[string]any{"available": false, "reason": "the old task definition is gone"}, "waiting_on": []any{}, "next_step": "x"}, false), true
		}
	}
	return "", false
}

func TestRequestByEnvironmentName(t *testing.T) {
	isolate(t)
	f := newFakeLane(t)
	f.extra = laneTools
	signedIn(t, f.URL)
	code, out, _ := runCLI([]string{"request", "--env", "checkout-prod", "--explain", "load test", "--json", "--url", f.URL, "scale", "the", "api"}, "")
	if code != 4 || strings.Contains(out, "e.example") || !strings.Contains(out, `"link_withheld":"the approval_url Edict sent is not on `+f.URL+`"`) {
		t.Fatalf("exit %d, %q", code, out)
	}
	sent := lastArgs(f)
	for _, want := range []string{`"environment_id":"id-1"`, `"description":"scale the api"`, `"operation":"update"`, `"agent_explanation":"load test"`, `"kind":"spec_change"`} {
		if !strings.Contains(sent, want) {
			t.Errorf("request lacks %s: %s", want, sent)
		}
	}
}

func TestRequestNeedsEnvironmentChoice(t *testing.T) {
	isolate(t)
	f := newFakeLane(t)
	f.extra = laneTools
	signedIn(t, f.URL)
	code, out, _ := runCLI([]string{"request", "--url", f.URL, "scale the api"}, "")
	if code != 3 || !strings.Contains(out, `"needs_choice": "environment"`) {
		t.Fatalf("no env: exit %d, %q", code, out)
	}
	code, out, _ = runCLI([]string{"request", "--env", "shared", "--url", f.URL, "scale"}, "")
	if code != 3 || !strings.Contains(out, "id-2") || !strings.Contains(out, "id-3") {
		t.Fatalf("ambiguous: exit %d, %q", code, out)
	}
	for _, c := range f.calls {
		if strings.Contains(c, "request_change") {
			t.Error("a request was sent without a single environment")
		}
	}
}

func TestRequestFileKeepsTheEnvelope(t *testing.T) {
	isolate(t)
	f := newFakeLane(t)
	f.extra = laneTools
	signedIn(t, f.URL)
	path := filepath.Join(t.TempDir(), "change.json")
	// Key order and a number past 2^53 survive: the file is sent as given.
	body := `{"intent":{"kind":"action","targets":[{"arn":"arn:aws:ecs:x"}],"action":{"verb":"ecs.rollback","arguments":{"to_revision":9007199254740993}}},"idempotency_key":"k1"}`
	if err := os.WriteFile(path, []byte(body+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, _ := runCLI([]string{"request", "--file", path, "--json", "--url", f.URL}, "")
	if sent := lastRaw(f); code != 4 || sent != body {
		t.Fatalf("exit %d, sent %s", code, sent)
	}
	// With an explanation added, the rest keeps its numbers exactly.
	code, _, _ = runCLI([]string{"request", "--file", path, "--explain", "why", "--json", "--url", f.URL}, "")
	if sent := lastRaw(f); code != 4 || !strings.Contains(sent, "9007199254740993") || !strings.Contains(sent, `"agent_explanation":"why"`) {
		t.Fatalf("with --explain: exit %d, sent %s", code, sent)
	}
	if got := mustMap(t, lastRaw(f)); got["idempotency_key"] != "k1" {
		t.Errorf("sent %v", got)
	}
	if code, _, errOut := runCLI([]string{"request", "--file", path, "--env", "x", "--url", f.URL}, ""); code != 1 || !strings.Contains(errOut, "spec_change") {
		t.Errorf("--env with an action: %d %q", code, errOut)
	}
	if code, _, errOut := runCLI([]string{"request", "--file", "-", "--url", f.URL}, "[1]"); code != 1 || !strings.Contains(errOut, "JSON object") {
		t.Errorf("bad stdin: %d %q", code, errOut)
	}
}

func TestRequestInTerminalShowsPlanAndLink(t *testing.T) {
	isolate(t)
	forceTerminal = true
	t.Cleanup(func() { forceTerminal = false; scanner.src = nil })
	t.Setenv("NO_COLOR", "1")
	f := newFakeLane(t)
	f.extra = laneTools
	signedIn(t, f.URL)
	code, out, _ := runCLI([]string{"request", "--url", f.URL}, "scale the api\n1\n")
	for _, want := range []string{"Describe the change:", "Which environment?", "Plan", "`- 1. update AWS::ECS::Service api  (ecs:UpdateService)",
		".. waiting for approval", "The approval link Edict sent is not on " + f.URL, "Follow it with: edict status " + envID} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if code != 4 || strings.Contains(out, "e.example") {
		t.Errorf("exit %d, off-origin link shown:\n%s", code, out)
	}
}

// An approval link on the configured origin is shown, cleaned.
func TestRequestInTerminalShowsOnOriginLink(t *testing.T) {
	isolate(t)
	forceTerminal = true
	t.Cleanup(func() { forceTerminal = false; scanner.src = nil })
	t.Setenv("NO_COLOR", "1")
	f := newFakeLane(t)
	f.extra = func(name string, args map[string]any) (string, bool) {
		doc, ok := laneTools(name, args)
		return strings.ReplaceAll(doc, "https://e.example", f.URL), ok
	}
	signedIn(t, f.URL)
	code, out, _ := runCLI([]string{"request", "--env", envID, "--url", f.URL, "scale"}, "")
	if code != 4 || !strings.Contains(out, "Approve in the web app: "+f.URL+"/approve/"+envID) || strings.Contains(out, "not on") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
}

func TestUndo(t *testing.T) {
	isolate(t)
	f := newFakeLane(t)
	f.extra = laneTools
	signedIn(t, f.URL)
	code, out, _ := runCLI([]string{"undo", "--url", f.URL}, "")
	if code != 3 || !strings.Contains(out, "the old task definition is gone") {
		t.Fatalf("candidates: exit %d, %q", code, out)
	}
	code, out, _ = runCLI([]string{"undo", "rc-1", "--json", "--url", f.URL}, "")
	if code != 4 || lastArgs(f) != `{"receipt_id":"rc-1"}` || !strings.Contains(out, envID) {
		t.Fatalf("undo: exit %d, %q, sent %s", code, out, lastArgs(f))
	}
	code, out, _ = runCLI([]string{"undo", "rc-refuse", "--url", f.URL}, "")
	if code != 5 || !strings.Contains(out, "Rule: undo.off") || !strings.Contains(out, "What you can do: Ask an admin.") {
		t.Fatalf("refused: exit %d, %q", code, out)
	}

	forceTerminal = true
	t.Cleanup(func() { forceTerminal = false; scanner.src = nil })
	code, out, _ = runCLI([]string{"undo", "--url", f.URL}, "1\n\n")
	if !strings.Contains(out, "cannot choose: the old task definition is gone") || !strings.Contains(out, "That one cannot be chosen") ||
		!strings.Contains(out, "Nothing chosen.") || code != 0 {
		t.Fatalf("picker: exit %d, %q", code, out)
	}
	before := len(f.calls)
	code, out, _ = runCLI([]string{"undo", "rc-1", "--url", f.URL}, "n\n")
	if code != 0 || !strings.Contains(out, "Nothing sent.") || len(f.calls) != before {
		t.Fatalf("declined: exit %d, %q", code, out)
	}
	var o, e strings.Builder
	code = Run([]string{"undo", "rc-1", "--url", f.URL}, iotest.ErrReader(errors.New("tty gone")), &o, &e)
	if code != 1 || !strings.Contains(e.String(), "could not read your answer: tty gone") || len(f.calls) != before {
		t.Fatalf("read error: exit %d, %q %q", code, o.String(), e.String())
	}
}

func TestOpen(t *testing.T) {
	isolate(t)
	f := newFakeLane(t)
	signedIn(t, f.URL)
	opened := fakeBrowser(t)
	// Without a terminal (an agent), the link is printed and nothing opens.
	code, out, _ := runCLI([]string{"open", envID, "--url", f.URL}, "")
	if code != 0 || strings.TrimSpace(out) != f.URL+"/approve" || len(*opened) != 0 {
		t.Fatalf("exit %d, %q, opened %v", code, out, *opened)
	}
	code, out, _ = runCLI([]string{"open", envID, "--no-browser", "--json", "--url", f.URL}, "")
	if code != 0 || !strings.Contains(out, `"url"`) || len(*opened) != 0 {
		t.Fatalf("json: exit %d, %q", code, out)
	}
	forceTerminal = true
	t.Cleanup(func() { forceTerminal = false })
	code, _, _ = runCLI([]string{"open", envID, "--url", f.URL}, "")
	if code != 0 || len(*opened) != 1 {
		t.Fatalf("terminal: exit %d, opened %v", code, *opened)
	}
	forceTerminal = false
	if code, _, _ := runCLI([]string{"open", "../../x", "--url", f.URL}, ""); code != 1 {
		t.Errorf("bad id: exit %d", code)
	}
	if code, out, _ := runCLI([]string{"open", "--url", f.URL}, ""); code != 3 || !strings.Contains(out, "env-1") {
		t.Errorf("no id: exit %d, %q", code, out)
	}
}

func lastRaw(f *fakeLane) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.raw) == 0 {
		return ""
	}
	return string(f.raw[len(f.raw)-1])
}

func lastArgs(f *fakeLane) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.calls) - 1; i >= 0; i-- {
		if a, ok := strings.CutPrefix(f.calls[i], "args:"); ok {
			return a
		}
	}
	return ""
}

func mustMap(t *testing.T, s string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestOpenOnlyFollowsLinksOnTheOrigin(t *testing.T) {
	origin := "https://platform.example.com"
	for link, want := range map[string]bool{
		origin + "/approve/x":                    true,
		"https://evil.example/approve/x":         false,
		"http://platform.example.com/approve/x":  false,
		"https://platform.example.com.evil.io/x": false,
		"https://user@platform.example.com/x":    false,
		"javascript:alert(1)":                    false,
		origin + "/approve/x\x1b[2J":             false,
		"":                                       false,
	} {
		if got := onOrigin(link, origin); got != want {
			t.Errorf("onOrigin(%q) = %v, want %v", link, got, want)
		}
	}
	if !onOrigin("http://127.0.0.1:8080/approve/x", "http://127.0.0.1:8080") {
		t.Error("loopback http origin refused")
	}
}
