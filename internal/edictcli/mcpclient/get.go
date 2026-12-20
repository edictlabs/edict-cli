package mcpclient

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
)

// Get reads one JSON document from an API path on the same origin, such
// as /api/v1/envelopes?state=executed, with the same sign-in.
func (c *Client) Get(ctx context.Context, path string, v any) error {
	body, err := c.rest(ctx, http.MethodGet, path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(body, v); err != nil {
		return fmt.Errorf("the reply from Edict is not valid JSON: %w", err)
	}
	return nil
}
