package mcpclient

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestGet(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Header.Get("Authorization") != "Bearer fresh":
			w.WriteHeader(http.StatusUnauthorized)
		case r.URL.Path == "/api/v1/bad":
			_, _ = w.Write([]byte("not json"))
		default:
			_, _ = w.Write([]byte(`{"items":[1]}`))
		}
	}))
	defer s.Close()
	tok := &fakeTokens{token: "stale", renewTo: "fresh"}
	c := New(s.URL+"/api/v1/mcp", s.Client(), tok)
	var v struct{ Items []int }
	if err := c.Get(context.Background(), "/api/v1/envelopes", &v); err != nil || len(v.Items) != 1 || tok.renewed != 1 {
		t.Fatalf("%v, %+v, renewed %d", err, v, tok.renewed)
	}
	if err := c.Get(context.Background(), "/api/v1/bad", &v); err == nil {
		t.Error("invalid JSON accepted")
	}
	tok = &fakeTokens{token: "stale", renewTo: "still-stale"}
	if err := New(s.URL+"/api/v1/mcp", s.Client(), tok).Get(context.Background(), "/api/v1/envelopes", &v); !errors.Is(err, ErrUnauthorized) {
		t.Errorf("refused twice: %v", err)
	}
}
