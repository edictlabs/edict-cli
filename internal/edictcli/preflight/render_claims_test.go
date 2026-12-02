package preflight

import (
	"strings"
	"testing"
)

// preflight looks for signs of credentials; it cannot prove there are none.
// No customer-facing text may say or imply otherwise.
func TestTextNeverClaimsNoneExist(t *testing.T) {
	banned := []string{"cannot reach your cloud", "keyless", "cannot reach the cloud"}
	for _, r := range []Result{Keyless, GovernedPath, Incomplete} {
		text := strings.ToLower(Explain(r) + " " + label(r))
		for _, b := range banned {
			if strings.Contains(text, b) {
				t.Errorf("%s text contains %q", r, b)
			}
		}
	}
	if !strings.Contains(Explain(Keyless), "does not prove there are none") {
		t.Error("none-found text must say it cannot prove absence")
	}
}
