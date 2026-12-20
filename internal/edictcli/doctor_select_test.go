package edictcli

import (
	"errors"
	"strings"
	"testing"

	"github.com/edictlabs/edict-cli/internal/edictcli/mcpsetup"
)

// Finding no MCP client is a fact; failing to look is a check that could
// not run, which fails doctor.
func TestDoctorTellsNoClientFromAFailure(t *testing.T) {
	isolateHooks(t)
	_, d := runDoctorJSON(t)
	if statusOf(d, "mcp") != "info" {
		t.Fatalf("no client: %q", statusOf(d, "mcp"))
	}
	old := selectMCPClients
	selectMCPClients = func([]string, mcpsetup.Locations) ([]mcpsetup.Client, error) {
		return nil, errors.New("config dir unreadable\x1b[2J")
	}
	t.Cleanup(func() { selectMCPClients = old })
	code, d := runDoctorJSON(t)
	if code != 1 || statusOf(d, "mcp") != "unknown" {
		t.Fatalf("failure: exit %d, %+v", code, d.Checks)
	}
	for _, c := range d.Checks {
		if c.ID == "mcp" && (!strings.Contains(c.Detail, "config dir unreadable") || strings.Contains(c.Detail, "\x1b")) {
			t.Errorf("detail = %q", c.Detail)
		}
	}
}
