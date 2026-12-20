// Package auth signs the edict CLI in to Edict and keeps its session.
//
// Sign-in is OAuth 2.1 for a native app (RFC 8252): edict registers itself
// as a public client, opens the browser at Edict's sign-in page, and
// receives the authorization code on a one-time listener on 127.0.0.1. The
// code is bound to edict with PKCE (S256), so nothing else that sees it can
// use it. The tokens go to the operating system's credential store and are
// never printed.
package auth

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	// Scope is what the CLI asks for: the same access an MCP client gets.
	Scope = "edictlabs:manage"
	// ClientName is how the CLI names itself when it registers, followed
	// by " on " and the machine's host name when there is one.
	ClientName = "edict CLI"
	// MCPPath is the API's MCP endpoint, the resource the token is for.
	MCPPath = "/api/v1/mcp"

	callbackPath   = "/callback"
	maxResponse    = 1 << 20
	requestTimeout = 30 * time.Second
	// SignInTimeout bounds how long login waits for the browser.
	SignInTimeout = 5 * time.Minute
)

// ErrSignedOut means there is no session, or it can no longer be renewed.
var ErrSignedOut = errors.New("not signed in to Edict; run edict login")

// Metadata is the part of the authorization server metadata edict uses.
type Metadata struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	RegistrationEndpoint  string `json:"registration_endpoint"`
}

// HTTPClient returns the client every call to Edict uses: bounded in time
// and never following a redirect, so a token is only ever sent to the URL
// edict chose.
func HTTPClient() *http.Client {
	return &http.Client{
		Timeout: requestTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// Discover reads the authorization server metadata for origin and checks
// that every endpoint is on that origin.
func Discover(ctx context.Context, hc *http.Client, origin string) (Metadata, error) {
	var m Metadata
	if err := getJSON(ctx, hc, origin+"/.well-known/oauth-authorization-server", &m); err != nil {
		return m, fmt.Errorf("could not read Edict's sign-in settings: %w", err)
	}
	if m.Issuer != origin {
		return m, fmt.Errorf("the sign-in settings name the issuer %q, not %q", m.Issuer, origin)
	}
	for _, e := range []string{m.AuthorizationEndpoint, m.TokenEndpoint, m.RegistrationEndpoint} {
		if !strings.HasPrefix(e, origin+"/") {
			return m, fmt.Errorf("the sign-in settings name an endpoint outside %s", origin)
		}
	}
	return m, nil
}

// SessionLabel is the name the CLI registers under, which Edict shows for
// the session: "edict CLI on HOST". It carries the short host name only,
// reduced to letters, digits and hyphens.
func SessionLabel(hostname string) string {
	host, _, _ := strings.Cut(hostname, ".")
	var b strings.Builder
	for _, r := range host {
		if b.Len() >= 63 {
			break
		}
		if r == '-' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return ClientName
	}
	return ClientName + " on " + b.String()
}

// Register registers the CLI as a public client named label and returns
// its client id.
func Register(ctx context.Context, hc *http.Client, m Metadata, label, version string) (string, error) {
	body, err := json.Marshal(map[string]any{
		"redirect_uris":    []string{"http://127.0.0.1" + callbackPath},
		"client_name":      label,
		"software_version": version,
		"grant_types":      []string{"authorization_code", "refresh_token"},
	})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.RegistrationEndpoint, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	var out struct {
		ClientID string `json:"client_id"`
	}
	if err := doJSON(hc, req, &out); err != nil {
		return "", fmt.Errorf("could not register the CLI with Edict: %w", err)
	}
	if out.ClientID == "" {
		return "", errors.New("could not register the CLI with Edict: no client id in the reply")
	}
	return out.ClientID, nil
}

// Tokens is a token endpoint reply.
type Tokens struct {
	AccessToken           string `json:"access_token"`
	TokenType             string `json:"token_type"`
	ExpiresIn             int    `json:"expires_in"`
	RefreshToken          string `json:"refresh_token"`
	RefreshTokenExpiresIn int    `json:"refresh_token_expires_in"`
}

// Callback is a one-time listener for the authorization code.
type Callback struct {
	ln       net.Listener
	state    string
	verifier string
	result   chan callbackResult
}

type callbackResult struct {
	code string
	err  error
}

// Listen opens the listener on a free port of 127.0.0.1.
func Listen() (*Callback, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("could not open a local port for sign-in: %w", err)
	}
	state, err := randomString()
	if err != nil {
		_ = ln.Close()
		return nil, err
	}
	verifier, err := randomString()
	if err != nil {
		_ = ln.Close()
		return nil, err
	}
	return &Callback{ln: ln, state: state, verifier: verifier, result: make(chan callbackResult, 1)}, nil
}

// RedirectURI is the address the browser returns to.
func (cb *Callback) RedirectURI() string {
	return "http://" + cb.ln.Addr().String() + callbackPath
}

// AuthorizationURL is the sign-in page to open in the browser.
func (cb *Callback) AuthorizationURL(m Metadata, clientID, origin string) string {
	sum := sha256.Sum256([]byte(cb.verifier))
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {clientID},
		"redirect_uri":          {cb.RedirectURI()},
		"scope":                 {Scope},
		"resource":              {origin + MCPPath},
		"state":                 {cb.state},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(sum[:])},
		"code_challenge_method": {"S256"},
	}
	sep := "?"
	if strings.Contains(m.AuthorizationEndpoint, "?") {
		sep = "&"
	}
	return m.AuthorizationEndpoint + sep + q.Encode()
}

// Wait serves the listener until the browser returns with a code or ctx
// ends, then closes it.
func (cb *Callback) Wait(ctx context.Context) (string, error) {
	srv := &http.Server{Handler: http.HandlerFunc(cb.serve), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := srv.Serve(cb.ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			select {
			case cb.result <- callbackResult{err: fmt.Errorf("the local sign-in listener stopped: %w", err)}:
			default:
			}
		}
	}()
	defer func() { _ = srv.Close() }()
	select {
	case r := <-cb.result:
		return r.code, r.err
	case <-ctx.Done():
		return "", fmt.Errorf("sign-in did not finish: %w", ctx.Err())
	}
}

// Close releases the listener when Wait is never called.
func (cb *Callback) Close() error { return cb.ln.Close() }

func (cb *Callback) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != callbackPath || r.Method != http.MethodGet {
		http.NotFound(w, r)
		return
	}
	q := r.URL.Query()
	if subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(cb.state)) != 1 {
		// Not our sign-in: answer and keep waiting for the real one.
		http.Error(w, "This sign-in link is not the one edict opened.", http.StatusBadRequest)
		return
	}
	var res callbackResult
	switch {
	case q.Get("error") != "":
		res.err = fmt.Errorf("sign-in was not completed: %s", clean(q.Get("error")))
	case q.Get("code") == "":
		res.err = errors.New("sign-in returned no code")
	default:
		res.code = q.Get("code")
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	if res.err != nil {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, "Edict sign-in did not finish. Return to your terminal.\n")
	} else {
		_, _ = io.WriteString(w, "Signed in to Edict. You can close this tab and return to your terminal.\n")
	}
	select {
	case cb.result <- res:
	default:
	}
}

// Exchange trades the code for tokens.
func (cb *Callback) Exchange(ctx context.Context, hc *http.Client, m Metadata, clientID, origin, code string) (Tokens, error) {
	return tokenRequest(ctx, hc, m.TokenEndpoint, url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {cb.RedirectURI()},
		"client_id":     {clientID},
		"code_verifier": {cb.verifier},
		"resource":      {origin + MCPPath},
	})
}

// Refresh trades a refresh token for new tokens.
func Refresh(ctx context.Context, hc *http.Client, m Metadata, clientID, refreshToken string) (Tokens, error) {
	return tokenRequest(ctx, hc, m.TokenEndpoint, url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {refreshToken},
		"client_id":     {clientID},
	})
}

// errInvalidGrant is the token endpoint refusing a code or refresh token.
var errInvalidGrant = errors.New("invalid_grant")

func tokenRequest(ctx context.Context, hc *http.Client, endpoint string, form url.Values) (Tokens, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return Tokens{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var t Tokens
	if err := doJSON(hc, req, &t); err != nil {
		return Tokens{}, err
	}
	if t.AccessToken == "" || !strings.EqualFold(t.TokenType, "bearer") || t.ExpiresIn <= 0 {
		return Tokens{}, errors.New("the token reply from Edict is incomplete")
	}
	return t, nil
}

func getJSON(ctx context.Context, hc *http.Client, u string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	return doJSON(hc, req, v)
}

func doJSON(hc *http.Client, req *http.Request, v any) error {
	req.Header.Set("Accept", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil {
		return err
	}
	if len(b) > maxResponse {
		return errors.New("the reply from Edict is too large")
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		var oe struct {
			Error       string `json:"error"`
			Description string `json:"error_description"`
		}
		if json.Unmarshal(b, &oe) == nil && oe.Error == "invalid_grant" {
			return errInvalidGrant
		}
		if oe.Error != "" {
			return fmt.Errorf("the Edict server answered %d: %s %s", resp.StatusCode, clean(oe.Error), clean(oe.Description))
		}
		return fmt.Errorf("the Edict server answered %d", resp.StatusCode)
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("the reply from Edict is not valid JSON: %w", err)
	}
	return nil
}

func randomString() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// clean keeps text from a server to printable ASCII and a sane length, so
// it cannot move the cursor or recolour the terminal.
func clean(s string) string {
	var b strings.Builder
	for _, r := range s {
		if b.Len() >= 200 {
			b.WriteString("...")
			break
		}
		if r >= 0x20 && r < 0x7f {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// renewWait is how long Renew waits for another edict process that is
// renewing the same sign-in to save its result.
var renewWait = 3 * time.Second
