package mcpclient

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// The reply is read as it arrives: a stream that stays open after it does
// not hold the call.
func TestEventStreamReplyBeforeStreamEnds(t *testing.T) {
	release := make(chan struct{})
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"structuredContent\":{\"state\":\"executed\"}}}\n\n"))
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(s.Close)
	t.Cleanup(func() { close(release) })
	done := make(chan error, 1)
	go func() {
		_, err := New(s.URL, s.Client(), &fakeTokens{token: "t"}).CallTool(context.Background(), "status", nil)
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the call waited for the stream to end")
	}
}

// An event stream over the size limit is refused.
func TestEventStreamTooLarge(t *testing.T) {
	s := replyServer(t, "text/event-stream", "data: "+strings.Repeat("x", maxResponse+10)+"\n\n")
	if _, err := New(s.URL, s.Client(), &fakeTokens{token: "t"}).CallTool(context.Background(), "status", nil); err == nil ||
		!strings.Contains(err.Error(), "too large") {
		t.Fatalf("got %v", err)
	}
}

func TestCleanDropsControlAndFormatCharacters(t *testing.T) {
	in := "ok\x1b[2J \u202Eevil\u202C \u2066x\u2069 zero\u200Bwidth\uFEFF line\u2028para\u2029 tab\there"
	got := clean(in)
	for _, r := range []rune{'\x1b', '\u202E', '\u202C', '\u2066', '\u2069', '\u200B', '\uFEFF', '\u2028', '\u2029', '\t'} {
		if strings.ContainsRune(got, r) {
			t.Errorf("clean kept %U: %q", r, got)
		}
	}
	if !strings.Contains(got, "evil") || !strings.Contains(got, "zerowidth") {
		t.Errorf("clean dropped text: %q", got)
	}
}

// replyServer answers every call with body and content type.
func replyServer(t *testing.T, contentType, body string) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", contentType)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(s.Close)
	return s
}

func TestEventStreamReply(t *testing.T) {
	body := "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\"}\n\n" +
		"event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":1,\n" +
		"data: \"result\":{\"structuredContent\":{\"state\":\"executed\"}}}\n\n"
	s := replyServer(t, "text/event-stream", body)
	res, err := New(s.URL, s.Client(), &fakeTokens{token: "t"}).CallTool(context.Background(), "status", nil)
	if err != nil || string(res.Structured) != `{"state":"executed"}` {
		t.Fatalf("%s %v", res.Structured, err)
	}
	s = replyServer(t, "text/event-stream", "data: {\"jsonrpc\":\"2.0\",\"id\":99,\"result\":{}}\n\n")
	if _, err := New(s.URL, s.Client(), &fakeTokens{token: "t"}).CallTool(context.Background(), "status", nil); err == nil ||
		!strings.Contains(err.Error(), "no reply to this request") {
		t.Fatalf("stream without our reply: %v", err)
	}
}

func TestBadReplies(t *testing.T) {
	cases := map[string]*httptest.Server{
		"not JSON":  replyServer(t, "text/html", "<html>"),
		"too large": replyServer(t, "application/json", strings.Repeat(" ", maxResponse+10)),
		"not RPC":   replyServer(t, "application/json", "[1,2]"),
	}
	for name, s := range cases {
		if _, err := New(s.URL, s.Client(), &fakeTokens{token: "t"}).CallTool(context.Background(), "status", nil); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// A non-2xx reply that is not JSON-RPC keeps its HTTP status.
func TestHTTPErrorReplyKeepsStatus(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"code":"forbidden","detail":"MCP clients cannot call this route"}`))
	}))
	defer s.Close()
	_, err := New(s.URL, s.Client(), &fakeTokens{token: "t"}).CallTool(context.Background(), "status", nil)
	var he *HTTPError
	if !errors.As(err, &he) || he.Status != http.StatusForbidden || !strings.Contains(he.Detail, "cannot call") {
		t.Fatalf("err = %v", err)
	}
}
