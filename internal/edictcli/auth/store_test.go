package auth

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

// memoryStore is an in-memory credential store for tests.
type memoryStore map[string][]byte

func (m memoryStore) Get(a string) ([]byte, error) {
	if v, ok := m[a]; ok {
		return v, nil
	}
	return nil, ErrNotFound
}
func (m memoryStore) Set(a string, s []byte) error { m[a] = append([]byte(nil), s...); return nil }
func (m memoryStore) Delete(a string) error {
	if _, ok := m[a]; !ok {
		return ErrNotFound
	}
	delete(m, a)
	return nil
}

var t0 = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

func at(t time.Time) func() time.Time { return func() time.Time { return t } }

func TestSaveLoadDelete(t *testing.T) {
	kc := memoryStore{}
	if _, err := Load(kc, "https://e.example"); !errors.Is(err, ErrSignedOut) {
		t.Fatalf("empty: %v", err)
	}
	r := NewRecord("https://e.example", "cli-1", Tokens{AccessToken: "a", ExpiresIn: 60, RefreshToken: "r", RefreshTokenExpiresIn: 120}, t0)
	if err := Save(kc, r); err != nil {
		t.Fatal(err)
	}
	got, err := Load(kc, "https://e.example")
	if err != nil || got.AccessToken != "a" || !got.RefreshExpires.Equal(t0.Add(2*time.Minute)) {
		t.Fatalf("load: %+v %v", got, err)
	}
	if _, err := Load(kc, "https://other.example"); !errors.Is(err, ErrSignedOut) {
		t.Errorf("other origin: %v", err)
	}
	kc["https://bad.example"] = []byte("not json")
	if _, err := Load(kc, "https://bad.example"); err == nil || !strings.Contains(err.Error(), "damaged") {
		t.Errorf("damaged: %v", err)
	}
	if had, err := Delete(kc, "https://e.example"); !had || err != nil {
		t.Errorf("delete: %v %v", had, err)
	}
	if had, err := Delete(kc, "https://e.example"); had || err != nil {
		t.Errorf("second delete: %v %v", had, err)
	}
}

func TestAccessTokenRenews(t *testing.T) {
	f := newFakeServer(t)
	kc := memoryStore{}
	r := NewRecord(f.URL, "cli-1", Tokens{AccessToken: "a0", ExpiresIn: 3600, RefreshToken: "r0", RefreshTokenExpiresIn: 86400}, t0)
	if err := Save(kc, r); err != nil {
		t.Fatal(err)
	}
	ctx, hc := context.Background(), HTTPClient()
	if tok, err := AccessToken(ctx, kc, hc, f.URL, at(t0)); err != nil || tok != "a0" {
		t.Fatalf("valid token: %q %v", tok, err)
	}
	tok, err := AccessToken(ctx, kc, hc, f.URL, at(t0.Add(time.Hour)))
	if err != nil || tok != testJWT("a1") {
		t.Fatalf("renewed: %q %v", tok, err)
	}
	saved, err := Load(kc, f.URL)
	if err != nil {
		t.Fatal(err)
	}
	if saved.RefreshToken != "r1" {
		t.Errorf("rotated refresh token not saved: %+v", saved)
	}
	// Another process renewed with r1 first: this one finds its result.
	if tok, err := Renew(ctx, kc, hc, r, at(t0.Add(time.Hour))); err != nil || tok != testJWT("a1") {
		t.Errorf("stale renew: %q, %v; want the saved a1", tok, err)
	}
	// Past the refresh token's life there is nothing to renew with.
	if _, err := AccessToken(ctx, kc, hc, f.URL, at(t0.Add(40*24*time.Hour))); !errors.Is(err, ErrSignedOut) {
		t.Errorf("expired: %v", err)
	}
}

func TestRenewRefusedSignsOut(t *testing.T) {
	f := newFakeServer(t)
	kc := memoryStore{}
	r := NewRecord(f.URL, "cli-1", Tokens{AccessToken: "a0", ExpiresIn: 60, RefreshToken: "revoked", RefreshTokenExpiresIn: 86400}, t0)
	if err := Save(kc, r); err != nil {
		t.Fatal(err)
	}
	if _, err := Renew(context.Background(), kc, HTTPClient(), r, at(t0.Add(time.Hour))); !errors.Is(err, ErrSignedOut) {
		t.Fatalf("err = %v", err)
	}
}

func TestIdentityOf(t *testing.T) {
	id := IdentityOf(testJWT("x"))
	if id.Email != "dev@example.com" || id.OrgID != "org-1" || id.Name != "Dev" {
		t.Errorf("identity = %+v", id)
	}
	if (IdentityOf("not-a-jwt") != Identity{}) {
		t.Error("garbage gave an identity")
	}
}

// TestSystemStore writes, reads and deletes a test item in this machine's
// real credential store. It runs only when asked, because it touches the
// store: EDICT_SYSTEM_STORE_TEST=1 go test ./internal/edictcli/auth -run SystemStore
func TestSystemStore(t *testing.T) {
	if os.Getenv("EDICT_SYSTEM_STORE_TEST") != "1" {
		t.Skip("set EDICT_SYSTEM_STORE_TEST=1 to use the real credential store")
	}
	const account = "https://store-test.invalid"
	_, _ = Delete(System, account)
	// A realistic record, as large as a real sign-in.
	r := NewRecord(account, "edictlabs-mcp-0123456789abcdef0123456789abcdef",
		Tokens{AccessToken: testJWT(strings.Repeat("j", 700)), ExpiresIn: 60, RefreshToken: strings.Repeat("r", 120), RefreshTokenExpiresIn: 60}, t0)
	if err := Save(System, r); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = Delete(System, account) })
	r.AccessToken = "d.e.f\"quoted\\"
	if err := Save(System, r); err != nil {
		t.Fatalf("replace: %v", err)
	}
	got, err := Load(System, account)
	if err != nil || got.AccessToken != r.AccessToken || got.RefreshToken != r.RefreshToken {
		t.Fatalf("load: %+v %v", got, err)
	}
	if had, err := Delete(System, account); !had || err != nil {
		t.Fatalf("delete: %v %v", had, err)
	}
	if _, err := Load(System, account); !errors.Is(err, ErrSignedOut) {
		t.Fatalf("after delete: %v", err)
	}
}

// failingStore reads fine but cannot be written.
type failingStore struct{ memoryStore }

func (failingStore) Set(string, []byte) error { return ErrUnavailable }

func TestProbe(t *testing.T) {
	kc := memoryStore{}
	if err := Probe(kc); err != nil || len(kc) != 0 {
		t.Fatalf("probe: %v, left %v", err, kc)
	}
	if err := Probe(failingStore{memoryStore{}}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("unwritable store: %v", err)
	}
}

// A sign-in with a realistic token fits every store; one too large for
// the smallest store is refused before it reaches any.
func TestRecordSize(t *testing.T) {
	kc := memoryStore{}
	access := testJWT(strings.Repeat("j", 700))
	r := NewRecord("https://platform.example.com", "edictlabs-mcp-0123456789abcdef0123456789abcdef",
		Tokens{AccessToken: access, ExpiresIn: 28800, RefreshToken: strings.Repeat("r", 120), RefreshTokenExpiresIn: 2592000}, t0)
	r.Label = "edict CLI on build-host-01"
	if err := Save(kc, r); err != nil {
		t.Fatalf("realistic record (%d byte token): %v", len(access), err)
	}
	r.AccessToken = strings.Repeat("x", 3000)
	if err := Save(kc, r); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("oversized record: %v", err)
	}
}

// errorStore fails every read.
type errorStore struct{ memoryStore }

func (errorStore) Get(string) ([]byte, error) { return nil, ErrUnavailable }

func TestRenewReportsStoreErrors(t *testing.T) {
	f := newFakeServer(t)
	r := NewRecord(f.URL, "cli-1", Tokens{AccessToken: "a0", ExpiresIn: 60, RefreshToken: "revoked", RefreshTokenExpiresIn: 86400}, t0)
	if _, err := Renew(context.Background(), errorStore{memoryStore{}}, HTTPClient(), r, at(t0.Add(time.Hour))); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, want the store's error", err)
	}
}
