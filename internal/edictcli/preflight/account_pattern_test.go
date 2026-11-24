package preflight

import "testing"

// TestValidAccountID pins the account rule preflight applies to the aws CLI's
// output: exactly 12 ASCII digits, nothing around them. The same inputs are
// checked against the server's account rule by a test on the server side.
func TestValidAccountID(t *testing.T) {
	for _, tc := range []struct {
		id   string
		want bool
	}{
		{"123456789012", true},
		{"000000000000", true},
		{"", false},
		{"12345678901", false},
		{"1234567890123", false},
		{"12345678901a", false},
		{"123456789012\n", false},
		{" 123456789012", false},
		{"１２３４５６７８９０１２", false},
	} {
		if got := ValidAccountID(tc.id); got != tc.want {
			t.Errorf("ValidAccountID(%q) = %v, want %v", tc.id, got, tc.want)
		}
	}
}
