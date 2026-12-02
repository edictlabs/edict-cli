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
