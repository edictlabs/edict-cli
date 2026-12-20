package mcpclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// Delete sends DELETE to an API path on the same origin, with the same
// sign-in. Any 2xx reply is success.
func (c *Client) Delete(ctx context.Context, path string) error {
	_, err := c.rest(ctx, http.MethodDelete, path)
	return err
}

// rest calls an API path on the same origin with the sign-in, renewing it
// once on 401, and returns the body of a 2xx reply. Edict allows the CLI's
// sign-in only the routes an MCP client may use.
func (c *Client) rest(ctx context.Context, method, path string) ([]byte, error) {
	if !strings.HasPrefix(path, "/api/v1/") {
		return nil, fmt.Errorf("refusing to call %q: not an API path", path)
	}
	origin, ok := strings.CutSuffix(c.endpoint, "/api/v1/mcp")
	if !ok {
		return nil, errors.New("the MCP endpoint is not an Edict origin")
	}
	token, err := c.tokens.Token(ctx)
	if err != nil {
		return nil, err
	}
	status, body, err := c.send(ctx, method, origin+path, token)
	if status == http.StatusUnauthorized {
		if token, err = c.tokens.Renew(ctx); err != nil {
			return nil, err
		}
		status, body, err = c.send(ctx, method, origin+path, token)
		if status == http.StatusUnauthorized {
			return nil, ErrUnauthorized
		}
	}
	if err != nil {
		return nil, err
	}
	if status < 200 || status > 299 {
		var p struct {
			Detail string `json:"detail"`
		}
		if json.Unmarshal(body, &p) != nil {
			p.Detail = ""
		}
		return nil, &HTTPError{Status: status, Detail: clean(p.Detail)}
	}
	return body, nil
}

// HTTPError is a non-2xx reply from an API path.
type HTTPError struct {
	Status int
	Detail string
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("the Edict server answered %d: %s", e.Status, e.Detail)
}

func (c *Client) send(ctx context.Context, method, u, token string) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, u, nil)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("could not reach Edict: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil {
		return resp.StatusCode, nil, fmt.Errorf("could not read the reply from Edict: %w", err)
	}
	if len(b) > maxResponse {
		return resp.StatusCode, nil, errors.New("the reply from Edict is too large")
	}
	return resp.StatusCode, b, nil
}
