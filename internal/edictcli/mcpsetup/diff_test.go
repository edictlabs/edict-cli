package mcpsetup

import (
	"strings"
	"testing"

	"github.com/edictlabs/edict-cli/internal/edictcli/configfile"
)

// TestDiffRedactsNeighbours: secrets in other entries near the edict
// entry never reach the printed diff, on context or changed lines, and
// the edict entry's own values stay readable.
func TestDiffRedactsNeighbours(t *testing.T) {
	const secret = "sk-SENTINEL-do-not-print"
	for _, old := range []string{
		"{\n  \"mcpServers\": {\n    \"other\": {\n      \"url\": \"https://x\",\n      \"headers\": {\"Authorization\": \"Bearer " + secret + "\"}\n    }\n  }\n}\n",
		`{"mcpServers":{"other":{"url":"https://x","env":{"TOKEN":"` + secret + `"}}}}`,
		"{\n  \"mcpServers\": {\n    \"edict\": {\"url\": \"https://old.example/api/v1/mcp\", \"headers\": {\"X\": \"" + secret + "\"}},\n    \"other\": {\"env\": {\"K\": \"" + secret + "\"}}\n  }\n}\n",
	} {
		value := httpEntry{Type: "http", URL: testURL}
		next, _, err := setEntry([]byte(old), "mcpServers", ServerName, value)
		if err != nil {
			t.Fatal(err)
		}
		diff := configfile.UnifiedDiff("c.json", []byte(old), next, entryStrings("mcpServers", []byte(old), next))
		if strings.Contains(diff, secret) || strings.Contains(diff, "Bearer") {
			t.Errorf("a secret reached the diff:\n%s", diff)
		}
		if !strings.Contains(diff, testURL) || !strings.Contains(diff, `"<redacted>"`) {
			t.Errorf("diff does not show the entry or redact the rest:\n%s", diff)
		}
	}
	// An old edict url that MCPURL would never produce (user info, a
	// query) is redacted; a valid one is shown.
	for old, show := range map[string]bool{
		"https://platform.edictlabs.ai/api/v1/mcp?token=" + secret:  false,
		"https://u:" + secret + "@platform.edictlabs.ai/api/v1/mcp": false,
		"https://old.example.com/api/v1/mcp":                        true,
	} {
		doc := []byte(`{"mcpServers": {"edict": {"type": "http", "url": "` + old + `"}}}`)
		keep := entryStrings("mcpServers", doc)
		if keep[old] != show || !keep["http"] {
			t.Errorf("entryStrings(%q) = %v, want shown %v", old, keep, show)
		}
	}
}
