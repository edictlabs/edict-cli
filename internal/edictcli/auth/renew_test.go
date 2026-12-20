package auth

import (
	"context"
	"errors"
	"testing"
	"time"
)

// Another edict process renewed first and saved a sign-in whose access
// token is about to lapse: this one renews again with the newer refresh
// token instead of signing out.
func TestRenewAfterAnotherProcessRenewed(t *testing.T) {
	f := newFakeServer(t)
	f.refresh = "r7" // the other process rotated r0 to r7
	kc := memoryStore{}
	stale := NewRecord(f.URL, "cli-1", Tokens{AccessToken: "a0", ExpiresIn: 60, RefreshToken: "r0", RefreshTokenExpiresIn: 86400}, t0)
	saved := NewRecord(f.URL, "cli-1", Tokens{AccessToken: "a7", ExpiresIn: 60, RefreshToken: "r7", RefreshTokenExpiresIn: 86400}, t0)
	if err := Save(kc, saved); err != nil {
		t.Fatal(err)
	}
	tok, err := Renew(context.Background(), kc, HTTPClient(), stale, at(t0.Add(time.Hour)))
	if err != nil || tok == "a0" || tok == "a7" {
		t.Fatalf("token %q, err %v", tok, err)
	}
	if got, err := Load(kc, f.URL); err != nil || got.RefreshToken != f.refresh {
		t.Fatalf("saved %+v, %v; server holds %q", got, err, f.refresh)
	}
}

// The other process saves a moment after this one is refused.
func TestRenewWaitsForTheOtherProcessToSave(t *testing.T) {
	f := newFakeServer(t)
	f.refresh = "r7"
	kc := &lockedStore{m: memoryStore{}}
	stale := NewRecord(f.URL, "cli-1", Tokens{AccessToken: "a0", ExpiresIn: 60, RefreshToken: "r0", RefreshTokenExpiresIn: 86400}, t0)
	if err := Save(kc, stale); err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(300 * time.Millisecond)
		_ = Save(kc, NewRecord(f.URL, "cli-1", Tokens{AccessToken: "fresh", ExpiresIn: 28800, RefreshToken: "r7", RefreshTokenExpiresIn: 86400}, t0.Add(time.Hour)))
	}()
	tok, err := Renew(context.Background(), kc, HTTPClient(), stale, at(t0.Add(time.Hour)))
	if err != nil || tok != "fresh" {
		t.Fatalf("token %q, err %v", tok, err)
	}
}

// With no newer sign-in to find, a refused renewal signs out.
func TestRenewSignsOutWhenNothingNewerAppears(t *testing.T) {
	old := renewWait
	renewWait = 200 * time.Millisecond
	t.Cleanup(func() { renewWait = old })
	f := newFakeServer(t)
	f.refresh = "r7"
	kc := memoryStore{}
	stale := NewRecord(f.URL, "cli-1", Tokens{AccessToken: "a0", ExpiresIn: 60, RefreshToken: "r0", RefreshTokenExpiresIn: 86400}, t0)
	if err := Save(kc, stale); err != nil {
		t.Fatal(err)
	}
	if _, err := Renew(context.Background(), kc, HTTPClient(), stale, at(t0.Add(time.Hour))); !errors.Is(err, ErrSignedOut) {
		t.Fatalf("err = %v", err)
	}
}

func TestDiscoverRefusesEndpointsOffTheOrigin(t *testing.T) {
	f := newFakeServer(t)
	f.tokenEndpoint = "https://elsewhere.example/token"
	if _, err := Discover(context.Background(), HTTPClient(), f.URL); err == nil {
		t.Fatal("a token endpoint on another host was accepted")
	}
}
