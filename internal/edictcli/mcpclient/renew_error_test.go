package mcpclient

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// countingServer answers 401 to every call and counts them.
func countingServer(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	calls := new(atomic.Int32)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(s.Close)
	return s, calls
}

// A renewal that fails is returned, and the request is not sent again.
func TestRenewalErrorReachesTheCaller(t *testing.T) {
	s, calls := countingServer(t)
	tok := &fakeTokens{token: "stale"}
	_, err := New(s.URL+"/api/v1/mcp", s.Client(), tok).CallTool(context.Background(), "status", nil)
	if err == nil || err.Error() != "signed out" || calls.Load() != 1 || tok.renewed != 1 {
		t.Fatalf("err %v, calls %d, renewed %d", err, calls.Load(), tok.renewed)
	}
}

// The API path renews once on 401 and gives up on a second 401.
func TestRestRenewsOnce(t *testing.T) {
	s, calls := countingServer(t)
	tok := &fakeTokens{token: "stale", renewTo: "also-stale"}
	err := New(s.URL+"/api/v1/mcp", s.Client(), tok).Delete(context.Background(), "/api/v1/me/sessions/current")
	if !errors.Is(err, ErrUnauthorized) || calls.Load() != 2 || tok.renewed != 1 {
		t.Fatalf("err %v, calls %d, renewed %d", err, calls.Load(), tok.renewed)
	}
	tok = &fakeTokens{token: "stale"}
	if err := New(s.URL+"/api/v1/mcp", s.Client(), tok).Delete(context.Background(), "/api/v1/me/sessions/current"); err == nil || err.Error() != "signed out" {
		t.Fatalf("renewal error: %v", err)
	}
}
