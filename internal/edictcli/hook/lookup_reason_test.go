package hook

import (
	"strings"
	"testing"
)

// A steered command's reason sends a change to request_change and a lookup
// to the read tools, and never tells the agent to send a lookup as a
// spec_change.
func TestReasonSeparatesLookupFromChange(t *testing.T) {
	r := Reason(&Finding{Tool: "aws", Command: "aws s3 ls"})
	i := strings.Index(r, "To look something up")
	if i < 0 {
		t.Fatalf("no lookup advice: %s", r)
	}
	change, lookup := r[:i], r[i:]
	for _, want := range []string{MCPToolListResources, MCPToolGetEnvironment, MCPToolListDiscoveredResources, "not a live AWS call", "out of date", "tell the user", "Never send a lookup"} {
		if !strings.Contains(lookup, want) {
			t.Errorf("lookup advice lacks %q: %s", want, lookup)
		}
	}
	if !strings.Contains(change, "To change something, call the Edict MCP tool "+MCPToolRequestChange) {
		t.Errorf("change advice missing: %s", r)
	}
	if strings.Contains(strings.ReplaceAll(lookup, "as a spec_change; that asks for a change", ""), "spec_change") {
		t.Errorf("lookup advice suggests a spec_change: %s", lookup)
	}
}

// The reason puts MCP first and the edict CLI after it, as the fallback
// for changes only: the fallback sits inside the change advice, and a
// lookup without the read tools goes to the user.
func TestReasonFallsBackToTheCLIForChanges(t *testing.T) {
	r := Reason(&Finding{Tool: "aws", Command: "aws s3 ls"})
	mcp := strings.Index(r, "call the Edict MCP tool "+MCPToolRequestChange)
	cli := strings.Index(r, "If "+MCPToolRequestChange+" is not in your tools, or it errors")
	lookup := strings.Index(r, "To look something up")
	if mcp < 0 || cli < mcp || lookup < cli {
		t.Fatalf("not MCP, then the CLI, then lookups: %s", r)
	}
	change := r[cli:lookup]
	for _, want := range []string{"`edict request --json --env", "`edict status ID --wait --json`", "Always pass --json", "approval link", "`edict login`"} {
		if !strings.Contains(change, want) {
			t.Errorf("CLI fallback lacks %q: %s", want, r)
		}
	}
	if strings.Contains(r[lookup:], "edict ") {
		t.Errorf("lookup advice sends the agent to the CLI: %s", r[lookup:])
	}
	if !strings.Contains(r[lookup:], "If the read tools are not in your tools, or none has the answer, tell the user") {
		t.Errorf("lookup advice does not send the agent to the user: %s", r[lookup:])
	}
}

// The hook never steers edict itself, even when its arguments name a
// steered tool, so the fallback it points to always runs.
func TestEdictIsNeverSteered(t *testing.T) {
	for _, cmd := range []string{
		"edict request --env checkout-prod \"delete the aws s3 bucket logs\"",
		"edict request --file - <<'EOF'\n{\"intent\":{\"kind\":\"action\",\"action\":{\"command\":\"aws ecs update-service\"}}}\nEOF",
		"edict status 6f1c --wait --json",
		"edict login",
		"edict undo",
		"/usr/local/bin/edict environments",
	} {
		if f := Inspect(cmd); f != nil {
			t.Errorf("%q steered: %+v", cmd, f)
		}
	}
}
