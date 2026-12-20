package auth

import (
	"context"
	"testing"
	"time"
)

// On the retry pass, a newer sign-in with a usable access token is used,
// not thrown away.
func TestRenewRetryPassUsesANewerUsableSignIn(t *testing.T) {
	f := newFakeServer(t)
	f.refresh = "r9" // two other renewals happened: r0 to r7 to r9
	kc := &lockedStore{m: memoryStore{}}
	stale := NewRecord(f.URL, "cli-1", Tokens{AccessToken: "a0", ExpiresIn: 60, RefreshToken: "r0", RefreshTokenExpiresIn: 86400}, t0)
	middle := NewRecord(f.URL, "cli-1", Tokens{AccessToken: "a7", ExpiresIn: 60, RefreshToken: "r7", RefreshTokenExpiresIn: 86400}, t0)
	if err := Save(kc, middle); err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(500 * time.Millisecond)
		_ = Save(kc, NewRecord(f.URL, "cli-1", Tokens{AccessToken: "a9", ExpiresIn: 28800, RefreshToken: "r9", RefreshTokenExpiresIn: 86400}, t0.Add(time.Hour)))
	}()
	tok, err := Renew(context.Background(), kc, HTTPClient(), stale, at(t0.Add(time.Hour)))
	if err != nil || tok != "a9" {
		t.Fatalf("token %q, err %v", tok, err)
	}
}
