package preflight

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

// MetadataProbe answers whether an instance role is attached to the
// machine preflight runs on.
type MetadataProbe interface {
	InstanceRoleAttached(ctx context.Context) (bool, error)
}

// IMDS paths. The probe requests only the token and the role listing,
// whose body is the role name. It never requests
// iam/security-credentials/<role>, which returns the role's credentials.
// See https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/instance-metadata-retrieval.html
// and https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/instancedata-data-categories.html.
const (
	imdsEndpoint  = "http://169.254.169.254"
	imdsTokenPath = "/latest/api/token"
	imdsRolesPath = "/latest/meta-data/iam/security-credentials/"

	imdsTokenTTLHeader = "X-aws-ec2-metadata-token-ttl-seconds"
	imdsTokenHeader    = "X-aws-ec2-metadata-token"

	// imdsMaxBody bounds what the probe reads from a metadata response.
	imdsMaxBody = 1024
)

// IMDSProbe checks the EC2 instance metadata service.
type IMDSProbe struct {
	// Endpoint is the metadata service base URL.
	Endpoint string
	Client   *http.Client
}

// NewIMDSProbe returns a probe for the real metadata service. Off EC2 the
// address does not answer, so the timeouts are short. The client never
// uses a proxy, so the request cannot leave the machine through one, and
// never follows redirects.
func NewIMDSProbe() *IMDSProbe {
	dialer := &net.Dialer{Timeout: 300 * time.Millisecond}
	return &IMDSProbe{
		Endpoint: imdsEndpoint,
		Client: &http.Client{
			Timeout: time.Second,
			Transport: &http.Transport{
				Proxy:               nil,
				DialContext:         dialer.DialContext,
				DisableKeepAlives:   true,
				MaxIdleConns:        1,
				TLSHandshakeTimeout: time.Second,
			},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

// InstanceRoleAttached reports whether the metadata service lists an IAM
// role. A service that answers neither the token nor the listing request
// means this is not an EC2 instance (false, no error). A service that
// answers in an unexpected way is an error, so the check is reported as
// not run rather than as absent.
//
// A failed token request does not end the check: in a container on EC2
// with a PUT hop limit of 1 the token reply never arrives, yet an IMDSv1
// listing request still reaches the service, so the listing is always
// tried, without a token when there is none.
func (p *IMDSProbe) InstanceRoleAttached(ctx context.Context) (bool, error) {
	token, tokenAnswered, err := p.token(ctx)
	if err != nil {
		return false, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.Endpoint+imdsRolesPath, nil)
	if err != nil {
		return false, fmt.Errorf("metadata request: %w", err)
	}
	if token != "" {
		req.Header.Set(imdsTokenHeader, token)
	}
	resp, err := p.Client.Do(req)
	if err != nil {
		switch {
		case ctx.Err() != nil:
			return false, fmt.Errorf("metadata check: %w", ctx.Err())
		case tokenAnswered:
			return false, fmt.Errorf("metadata service did not answer the role listing: %w", err)
		default:
			// Neither request was answered (refused, no route or timeout):
			// not an EC2 instance.
			return false, nil
		}
	}
	body, err := readBounded(resp)
	if err != nil {
		return false, fmt.Errorf("metadata role listing: %w", err)
	}
	switch resp.StatusCode {
	case http.StatusOK:
		return strings.TrimSpace(body) != "", nil
	case http.StatusNotFound:
		return false, nil
	case http.StatusUnauthorized:
		return false, errors.New("metadata service requires a session token (IMDSv2) and did not issue one")
	default:
		return false, fmt.Errorf("metadata service answered the role listing with HTTP %d", resp.StatusCode)
	}
}

// token gets an IMDSv2 session token. answered is false when the request
// got no response at all; a response other than 200 is answered with no
// token. Either way the caller still tries the listing.
func (p *IMDSProbe) token(ctx context.Context) (token string, answered bool, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, p.Endpoint+imdsTokenPath, nil)
	if err != nil {
		return "", false, fmt.Errorf("metadata request: %w", err)
	}
	req.Header.Set(imdsTokenTTLHeader, "60")
	resp, err := p.Client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return "", false, fmt.Errorf("metadata check: %w", ctx.Err())
		}
		return "", false, nil
	}
	body, err := readBounded(resp)
	if err != nil {
		return "", true, fmt.Errorf("metadata token: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return "", true, nil
	}
	return strings.TrimSpace(body), true, nil
}

// readBounded reads at most imdsMaxBody bytes and closes the body.
func readBounded(resp *http.Response) (string, error) {
	b, readErr := io.ReadAll(io.LimitReader(resp.Body, imdsMaxBody))
	closeErr := resp.Body.Close()
	if err := errors.Join(readErr, closeErr); err != nil {
		return "", err
	}
	return string(b), nil
}
