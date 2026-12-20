package mcpclient

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type fakeTokens struct {
	token   string
	renewed int
	renewTo string
}

func (f *fakeTokens) Token(context.Context) (string, error) { return f.token, nil }
func (f *fakeTokens) Renew(context.Context) (string, error) {
	f.renewed++
	if f.renewTo == "" {
		return "", errors.New("signed out")
	}
	f.token = f.renewTo
	return f.token, nil
}

// server answers like the Edict MCP endpoint. valid is the token it accepts.
func server(t *testing.T, valid string, answer func(method string, params map[string]any) (int, string)) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+valid {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var req struct {
			ID     uint64         `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		meta, _ := req.Params["_meta"].(map[string]any)
		if r.Header.Get("MCP-Protocol-Version") != ProtocolVersion || r.Header.Get("Mcp-Method") != req.Method ||
			meta["io.modelcontextprotocol/protocolVersion"] != ProtocolVersion {
			t.Errorf("headers %v, meta %v", r.Header, meta)
		}
		status, result := answer(req.Method, req.Params)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		id, _ := json.Marshal(req.ID)
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":` + string(id) + `,` + result + `}`))
	}))
	t.Cleanup(s.Close)
	return s
}

func TestCallTool(t *testing.T) {
	s := server(t, "good", func(method string, params map[string]any) (int, string) {
		if method != "tools/call" || params["name"] != "status" {
			return 200, `"error":{"code":-32602,"message":"bad"}`
		}
		return 200, `"result":{"content":[{"type":"text","text":"{}"}],"structuredContent":{"state":"executed"},"isError":false}`
	})
	c := New(s.URL, s.Client(), &fakeTokens{token: "good"})
	res, err := c.CallTool(context.Background(), "status", map[string]string{"envelope_id": "x"})
	if err != nil || res.IsError || string(res.Structured) != `{"state":"executed"}` {
		t.Fatalf("%+v %v", res, err)
	}
	var rpc *RPCError
	if _, err := c.CallTool(context.Background(), "other", nil); !errors.As(err, &rpc) || rpc.Code != -32602 {
		t.Fatalf("rpc error: %v", err)
	}
}

func TestCallToolReportsToolError(t *testing.T) {
	s := server(t, "good", func(string, map[string]any) (int, string) {
		return 200, `"result":{"content":[{"type":"text","text":"{\"code\":\"forbidden\"}"}],"isError":true}`
	})
	res, err := New(s.URL, s.Client(), &fakeTokens{token: "good"}).CallTool(context.Background(), "request_change", nil)
	if err != nil || !res.IsError || !strings.Contains(string(res.Structured), "forbidden") {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestRenewsOnceOn401(t *testing.T) {
	s := server(t, "fresh", func(string, map[string]any) (int, string) {
		return 200, `"result":{"structuredContent":{"items":[]}}`
	})
	tok := &fakeTokens{token: "stale", renewTo: "fresh"}
	if _, err := New(s.URL, s.Client(), tok).CallTool(context.Background(), "list_pending", nil); err != nil || tok.renewed != 1 {
		t.Fatalf("renewed %d, err %v", tok.renewed, err)
	}
	tok = &fakeTokens{token: "stale", renewTo: "also-stale"}
	if _, err := New(s.URL, s.Client(), tok).CallTool(context.Background(), "list_pending", nil); !errors.Is(err, ErrUnauthorized) || tok.renewed != 1 {
		t.Fatalf("renewed %d, err %v", tok.renewed, err)
	}
}

func TestReadResource(t *testing.T) {
	s := server(t, "good", func(method string, params map[string]any) (int, string) {
		if method != "resources/read" || params["uri"] != "edict://receipts/r1" {
			return 200, `"error":{"code":-32602,"message":"bad"}`
		}
		return 200, `"result":{"contents":[{"uri":"edict://receipts/r1","mimeType":"application/json","text":"{\"receipt_id\":\"r1\"}"}]}`
	})
	got, err := New(s.URL, s.Client(), &fakeTokens{token: "good"}).ReadResource(context.Background(), "edict://receipts/r1")
	if err != nil || string(got) != `{"receipt_id":"r1"}` {
		t.Fatalf("%s %v", got, err)
	}
}

func TestRejectsMismatchedReply(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":999,"result":{}}`))
	}))
	defer s.Close()
	if _, err := New(s.URL, s.Client(), &fakeTokens{token: "t"}).CallTool(context.Background(), "status", nil); err == nil ||
		!strings.Contains(err.Error(), "different request") {
		t.Fatalf("err = %v", err)
	}
}
