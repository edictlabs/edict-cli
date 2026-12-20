package mcpclient

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPlainTextToolErrorBecomesDetail(t *testing.T) {
	s := server(t, "good", func(string, map[string]any) (int, string) {
		return 200, `"result":{"content":[{"type":"text","text":"Unknown tool: \u001b[2Jx"}],"isError":true}`
	})
	res, err := New(s.URL, s.Client(), &fakeTokens{token: "good"}).CallTool(context.Background(), "x", nil)
	if err != nil || !res.IsError || !strings.Contains(string(res.Structured), `"detail":"Unknown tool: [2Jx"`) {
		t.Fatalf("%s %v", res.Structured, err)
	}
}

func TestRPCErrorMessageIsCleaned(t *testing.T) {
	e := &RPCError{Code: -32000, Message: "bad\x1b[31m\nthing"}
	if strings.ContainsAny(e.Error(), "\x1b\n") {
		t.Fatalf("%q", e.Error())
	}
}

func TestDelete(t *testing.T) {
	var calls int
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete || r.URL.Path != "/api/v1/me/sessions/current" || r.Header.Get("Authorization") != "Bearer good" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		calls++
		w.WriteHeader(http.StatusNoContent)
	}))
	defer s.Close()
	c := New(s.URL+"/api/v1/mcp", s.Client(), &fakeTokens{token: "good"})
	if err := c.Delete(context.Background(), "/api/v1/me/sessions/current"); err != nil || calls != 1 {
		t.Fatalf("%v, %d calls", err, calls)
	}
	var he *HTTPError
	if err := c.Delete(context.Background(), "/api/v1/other"); !errors.As(err, &he) || he.Status != http.StatusBadRequest {
		t.Fatalf("other path: %v", err)
	}
	if err := c.Delete(context.Background(), "https://elsewhere.example/x"); err == nil {
		t.Fatal("a non-API path was called")
	}
}
