// Package mcpclient calls Edict's MCP endpoint with the CLI's sign-in: the
// same tools, with the same arguments and results, an MCP client uses.
package mcpclient

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
	"sync/atomic"
	"unicode"
)

const (
	// ProtocolVersion is the MCP version the CLI speaks.
	ProtocolVersion = "2026-07-28"
	maxResponse     = 8 << 20
)

// ErrUnauthorized means Edict refused the sign-in even after renewing it.
var ErrUnauthorized = errors.New("the Edict server did not accept the sign-in; run edict login")

// Tokens supplies the bearer token. Renew is called once when Edict
// answers 401, and returns a fresh token or an error.
type Tokens interface {
	Token(ctx context.Context) (string, error)
	Renew(ctx context.Context) (string, error)
}

// Client calls one Edict origin.
type Client struct {
	endpoint string
	http     *http.Client
	tokens   Tokens
	next     atomic.Uint64
}

// New returns a client for the MCP endpoint at endpoint.
func New(endpoint string, hc *http.Client, tokens Tokens) *Client {
	return &Client{endpoint: endpoint, http: hc, tokens: tokens}
}

// ToolResult is a tool's answer. IsError marks a refusal or failure the
// tool reported; Structured then holds its problem document.
type ToolResult struct {
	Structured json.RawMessage
	IsError    bool
}

type request struct {
	JSONRPC string `json:"jsonrpc"`
	ID      uint64 `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params"`
}

type meta struct {
	ProtocolVersion    string   `json:"io.modelcontextprotocol/protocolVersion"`
	ClientCapabilities struct{} `json:"io.modelcontextprotocol/clientCapabilities"`
}

// CallTool calls the named tool with args (nil means no arguments).
func (c *Client) CallTool(ctx context.Context, name string, args any) (ToolResult, error) {
	if args == nil {
		args = struct{}{}
	}
	params := struct {
		Name      string `json:"name"`
		Arguments any    `json:"arguments"`
		Meta      meta   `json:"_meta"`
	}{name, args, meta{ProtocolVersion: ProtocolVersion}}
	raw, err := c.call(ctx, "tools/call", name, params)
	if err != nil {
		return ToolResult{}, err
	}
	var res struct {
		StructuredContent json.RawMessage `json:"structuredContent"`
		Content           []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return ToolResult{}, fmt.Errorf("the reply from Edict is not a tool result: %w", err)
	}
	out := ToolResult{Structured: res.StructuredContent, IsError: res.IsError}
	if len(out.Structured) == 0 && len(res.Content) > 0 {
		text := res.Content[0].Text
		switch {
		case json.Valid([]byte(text)):
			out.Structured = json.RawMessage(text)
		case res.IsError:
			// A tool error in plain words becomes the problem's detail.
			if b, err := json.Marshal(map[string]string{"code": "tool_error", "detail": clean(text)}); err == nil {
				out.Structured = b
			}
		}
	}
	if len(out.Structured) == 0 {
		return ToolResult{}, errors.New("the reply from Edict has no result")
	}
	return out, nil
}

// ReadResource reads one resource, such as edict://receipts/ID, and
// returns its JSON.
func (c *Client) ReadResource(ctx context.Context, uri string) (json.RawMessage, error) {
	params := struct {
		URI  string `json:"uri"`
		Meta meta   `json:"_meta"`
	}{uri, meta{ProtocolVersion: ProtocolVersion}}
	raw, err := c.call(ctx, "resources/read", uri, params)
	if err != nil {
		return nil, err
	}
	var res struct {
		Contents []struct {
			Text string `json:"text"`
		} `json:"contents"`
	}
	if err := json.Unmarshal(raw, &res); err != nil || len(res.Contents) == 0 || !json.Valid([]byte(res.Contents[0].Text)) {
		return nil, errors.New("the reply from Edict is not a resource")
	}
	return json.RawMessage(res.Contents[0].Text), nil
}

// RPCError is a JSON-RPC error from the endpoint.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *RPCError) Error() string {
	return fmt.Sprintf("the Edict server refused the call (%d): %s", e.Code, clean(e.Message))
}

// clean keeps server text to printable characters on one line and a sane
// length, so it cannot move the cursor or change the terminal.
func clean(s string) string {
	var b strings.Builder
	for _, r := range s {
		if b.Len() >= 500 {
			b.WriteString("...")
			break
		}
		switch {
		case r == '\n' || r == '\t':
			b.WriteRune(' ')
		case hidden(r):
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func (c *Client) call(ctx context.Context, method, name string, params any) (json.RawMessage, error) {
	token, err := c.tokens.Token(ctx)
	if err != nil {
		return nil, err
	}
	raw, status, err := c.post(ctx, token, method, name, params)
	if status == http.StatusUnauthorized {
		if token, err = c.tokens.Renew(ctx); err != nil {
			return nil, err
		}
		raw, status, err = c.post(ctx, token, method, name, params)
		if status == http.StatusUnauthorized {
			return nil, ErrUnauthorized
		}
	}
	return raw, err
}

func (c *Client) post(ctx context.Context, token, method, name string, params any) (json.RawMessage, int, error) {
	id := c.next.Add(1)
	body, err := json.Marshal(request{JSONRPC: "2.0", ID: id, Method: method, Params: params})
	if err != nil {
		return nil, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("MCP-Protocol-Version", ProtocolVersion)
	req.Header.Set("Mcp-Method", method)
	req.Header.Set("Mcp-Name", name)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("could not reach Edict: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusUnauthorized {
		return nil, resp.StatusCode, ErrUnauthorized
	}
	var b []byte
	switch mt, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); mt {
	case "text/event-stream":
		// Streamable HTTP may answer with events; the reply is the
		// JSON-RPC message among them that answers this request, read as
		// it arrives: the stream may stay open after it.
		if b, err = sseReply(resp.Body, id); err != nil {
			return nil, resp.StatusCode, err
		}
	default:
		b, err = io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
		if err != nil {
			return nil, resp.StatusCode, fmt.Errorf("could not read the reply from Edict: %w", err)
		}
		if len(b) > maxResponse {
			return nil, resp.StatusCode, errReplyTooLarge
		}
		if mt != "application/json" {
			return nil, resp.StatusCode, fmt.Errorf("the Edict server answered %d with %q, not JSON", resp.StatusCode, mt)
		}
	}
	var out struct {
		ID     json.RawMessage `json:"id"`
		Result json.RawMessage `json:"result"`
		Error  *RPCError       `json:"error"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, resp.StatusCode, fmt.Errorf("the reply from Edict is not valid JSON-RPC: %w", err)
	}
	if out.Error == nil && len(out.Result) == 0 && (resp.StatusCode < 200 || resp.StatusCode > 299) {
		var p struct {
			Detail string `json:"detail"`
		}
		if json.Unmarshal(b, &p) != nil {
			p.Detail = ""
		}
		return nil, resp.StatusCode, &HTTPError{Status: resp.StatusCode, Detail: clean(p.Detail)}
	}
	if string(out.ID) != fmt.Sprint(id) {
		return nil, resp.StatusCode, errors.New("the reply from Edict answers a different request")
	}
	if out.Error != nil {
		return nil, resp.StatusCode, out.Error
	}
	return out.Result, resp.StatusCode, nil
}

// hidden reports runes that must not reach a terminal from server text:
// control characters, and format characters (text-direction overrides
// and isolates, zero-width characters) and line or paragraph separators, which
// can reorder or hide what a person reads.
func hidden(r rune) bool {
	return r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) ||
		unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029'
}

// errReplyTooLarge is a reply over maxResponse bytes.
var errReplyTooLarge = errors.New("the reply from Edict is too large")

// sseReply reads a text/event-stream body until the JSON-RPC message whose
// id is id, and returns that message's data. It reads at most maxResponse
// bytes.
func sseReply(body io.Reader, id uint64) ([]byte, error) {
	want := fmt.Sprint(id)
	var data []string
	flush := func() []byte {
		if len(data) == 0 {
			return nil
		}
		msg := []byte(strings.Join(data, "\n"))
		data = nil
		var probe struct {
			ID json.RawMessage `json:"id"`
		}
		if json.Unmarshal(msg, &probe) == nil && string(probe.ID) == want {
			return msg
		}
		return nil
	}
	r := bufio.NewReader(io.LimitReader(body, maxResponse+1))
	read := 0
	for {
		line, err := r.ReadString('\n')
		if read += len(line); read > maxResponse {
			return nil, errReplyTooLarge
		}
		line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		switch {
		case line == "":
			if msg := flush(); msg != nil {
				return msg, nil
			}
		case strings.HasPrefix(line, "data:"):
			data = append(data, strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("could not read the reply from Edict: %w", err)
		}
	}
	if msg := flush(); msg != nil {
		return msg, nil
	}
	return nil, errors.New("the event stream from Edict has no reply to this request")
}
