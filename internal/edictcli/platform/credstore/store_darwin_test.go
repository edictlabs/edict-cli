package credstore

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestPlainArg(t *testing.T) {
	for in, want := range map[string]bool{
		"https://platform.example.com": true,
		"http://127.0.0.1:8080":        true,
		"":                             false,
		`a"b`:                          false,
		`a\b`:                          false,
		"a\nb":                         false,
		"a\x00b":                       false,
		"a\x7fb":                       false,
		"ünï":                          false,
	} {
		if got := plainArg(in); got != want {
			t.Errorf("plainArg(%q) = %v, want %v", in, got, want)
		}
	}
}

// The command line security -i reads quotes every field, and the secret
// goes in base64, so no secret can end its quotes or start a new command.
func TestAddCommand(t *testing.T) {
	secret := []byte("{\"token\":\"a\\\"b\"}\n add-generic-password -s evil")
	line, err := addCommand("https://platform.example.com", secret)
	if err != nil {
		t.Fatal(err)
	}
	want := `add-generic-password -U -s "Edict CLI" -a "https://platform.example.com" -l "Edict CLI" -w "` +
		base64.StdEncoding.EncodeToString(secret) + "\"\n"
	if line != want {
		t.Fatalf("line = %q\nwant  %q", line, want)
	}
	if strings.Count(line, "\n") != 1 || strings.Count(line, `"`) != 8 {
		t.Errorf("the command is not one line with four quoted fields: %q", line)
	}
	for _, bad := range []string{`https://x" -s "other`, "https://x\n", ""} {
		if _, err := addCommand(bad, secret); err == nil {
			t.Errorf("account %q was accepted", bad)
		}
	}
}
