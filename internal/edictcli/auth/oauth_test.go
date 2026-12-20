package auth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeServer is a minimal Edict authorization server.
type fakeServer struct {
	*httptest.Server
	mu         sync.Mutex
	challenges map[string]string // code -> challenge
	refresh    string            // the one valid refresh token
	issued     int
	issuer     string // overrides the issuer in the metadata
	// tokenEndpoint overrides the token endpoint in the metadata.
	tokenEndpoint string
}

func newFakeServer(t *testing.T) *fakeServer {
	t.Helper()
	f := &fakeServer{challenges: map[string]string{}, refresh: "r0"}
	mux := http.NewServeMux()
	f.Server = httptest.NewServer(mux)
	t.Cleanup(f.Close)
	mux.HandleFunc("GET /.well-known/oauth-authorization-server", func(w http.ResponseWriter, _ *http.Request) {
		iss := f.URL
		if f.issuer != "" {
			iss = f.issuer
		}
		token := f.URL + "/api/v1/mcp/token"
		if f.tokenEndpoint != "" {
			token = f.tokenEndpoint
		}
		_ = json.NewEncoder(w).Encode(map[string]string{
			"issuer": iss, "authorization_endpoint": f.URL + "/api/v1/mcp/authorize",
			"token_endpoint": token, "registration_endpoint": f.URL + "/api/v1/mcp/register",
		})
	})
	mux.HandleFunc("POST /api/v1/mcp/register", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			RedirectURIs []string `json:"redirect_uris"`
			ClientName   string   `json:"client_name"`
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil || !strings.HasPrefix(req.ClientName, ClientName) || len(req.RedirectURIs) != 1 ||
			!strings.HasPrefix(req.RedirectURIs[0], "http://127.0.0.1") {
			http.Error(w, `{"error":"invalid_client_metadata"}`, http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"client_id":"cli-1"}`))
	})
	// authorize signs the person in at once and redirects with a code.
	mux.HandleFunc("GET /api/v1/mcp/authorize", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("code_challenge_method") != "S256" || q.Get("scope") != Scope || q.Get("resource") != f.URL+MCPPath {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		code := fmt.Sprintf("code-%d", len(f.challenges))
		f.challenges[code] = q.Get("code_challenge")
		f.mu.Unlock()
		http.Redirect(w, r, q.Get("redirect_uri")+"?code="+code+"&state="+url.QueryEscape(q.Get("state")), http.StatusFound)
	})
	mux.HandleFunc("POST /api/v1/mcp/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		f.mu.Lock()
		defer f.mu.Unlock()
		switch r.Form.Get("grant_type") {
		case "authorization_code":
			sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
			if ch, ok := f.challenges[r.Form.Get("code")]; !ok || ch != base64.RawURLEncoding.EncodeToString(sum[:]) {
				http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
				return
			}
			delete(f.challenges, r.Form.Get("code"))
		case "refresh_token":
			if r.Form.Get("refresh_token") != f.refresh {
				http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
				return
			}
		default:
			http.Error(w, `{"error":"unsupported_grant_type"}`, http.StatusBadRequest)
			return
		}
		f.issued++
		f.refresh = fmt.Sprintf("r%d", f.issued)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": testJWT(fmt.Sprintf("a%d", f.issued)), "token_type": "Bearer", "expires_in": 28800,
			"refresh_token": f.refresh, "refresh_token_expires_in": 2592000,
		})
	})
	return f
}

// testJWT is an unsigned token whose payload names a person.
func testJWT(id string) string {
	payload, _ := json.Marshal(map[string]string{"email": "dev@example.com", "name": "Dev", "org_id": "org-1", "user_id": "user-1", "jti": id})
	return "e30." + base64.RawURLEncoding.EncodeToString(payload) + ".sig"
}

// browse follows the sign-in link as a browser would.
func browse(link string) error {
	resp, err := http.Get(link)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	return nil
}

func TestSignInFlow(t *testing.T) {
	f := newFakeServer(t)
	ctx := context.Background()
	hc := HTTPClient()
	m, err := Discover(ctx, hc, f.URL)
	if err != nil {
		t.Fatal(err)
	}
	id, err := Register(ctx, hc, m, SessionLabel("build-7.example.com"), "1.0.0")
	if err != nil || id != "cli-1" {
		t.Fatalf("register: %q %v", id, err)
	}
	cb, err := Listen()
	if err != nil {
		t.Fatal(err)
	}
	link := cb.AuthorizationURL(m, id, f.URL)
	if !strings.Contains(link, "code_challenge_method=S256") || strings.Contains(link, cb.verifier) {
		t.Fatalf("link = %s", link)
	}
	errc := make(chan error, 1)
	go func() {
		// A request with the wrong state is refused and the wait goes on.
		if err := browse(cb.RedirectURI() + "?code=stolen&state=wrong"); err == nil {
			errc <- errors.New("wrong state accepted")
			return
		}
		errc <- browse(link)
	}()
	wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	code, err := cb.Wait(wctx)
	if err != nil || code == "" {
		t.Fatalf("wait: %q %v", code, err)
	}
	if err := <-errc; err != nil {
		t.Fatalf("browser: %v", err)
	}
	tokens, err := cb.Exchange(ctx, hc, m, id, f.URL, code)
	if err != nil || tokens.RefreshToken != "r1" || tokens.ExpiresIn != 28800 {
		t.Fatalf("exchange: %+v %v", tokens, err)
	}
	// The code is single use.
	if _, err := cb.Exchange(ctx, hc, m, id, f.URL, code); !errors.Is(err, errInvalidGrant) {
		t.Fatalf("second exchange: %v", err)
	}
}

func TestCallbackReportsRefusal(t *testing.T) {
	cb, err := Listen()
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		resp, err := http.Get(cb.RedirectURI() + "?error=access_denied%1b[31m&state=" + url.QueryEscape(cb.state))
		if err == nil {
			_ = resp.Body.Close()
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err = cb.Wait(ctx)
	if err == nil || !strings.Contains(err.Error(), "access_denied") || strings.Contains(err.Error(), "\x1b") {
		t.Fatalf("err = %v", err)
	}
}

func TestCallbackTimesOut(t *testing.T) {
	cb, err := Listen()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := cb.Wait(ctx); err == nil || !strings.Contains(err.Error(), "did not finish") {
		t.Fatalf("err = %v", err)
	}
}

func TestDiscoverChecksOrigin(t *testing.T) {
	f := newFakeServer(t)
	f.issuer = "https://elsewhere.example"
	if _, err := Discover(context.Background(), HTTPClient(), f.URL); err == nil || !strings.Contains(err.Error(), "issuer") {
		t.Fatalf("err = %v", err)
	}
}

func TestHTTPClientDoesNotFollowRedirects(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("redirect followed")
	}))
	defer target.Close()
	src := httptest.NewServer(http.RedirectHandler(target.URL, http.StatusFound))
	defer src.Close()
	var m Metadata
	if err := getJSON(context.Background(), HTTPClient(), src.URL, &m); err == nil {
		t.Fatal("redirect was accepted")
	}
}

func TestSessionLabel(t *testing.T) {
	for in, want := range map[string]string{
		"devbox.corp.example.com": "edict CLI on devbox",
		"Sams-MacBook-Pro.local":  "edict CLI on Sams-MacBook-Pro",
		"bad\x1bhost name":        "edict CLI on badhostname",
		"":                        "edict CLI",
		"...":                     "edict CLI",
	} {
		if got := SessionLabel(in); got != want {
			t.Errorf("SessionLabel(%q) = %q, want %q", in, got, want)
		}
	}
}
