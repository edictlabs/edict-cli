package preflight

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// imdsServer fakes the metadata service and records every request path.
type imdsServer struct {
	mu        sync.Mutex
	paths     []string
	tokenCode int
	rolesCode int
	roles     string
	sawToken  bool
	// tokenDelay holds the token reply back, as a PUT hop limit of 1
	// does for a container. Read-only once the server starts.
	tokenDelay time.Duration
}

func (s *imdsServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPut && s.tokenDelay > 0 {
		time.Sleep(s.tokenDelay)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.paths = append(s.paths, r.Method+" "+r.URL.Path)
	switch {
	case r.Method == http.MethodPut && r.URL.Path == imdsTokenPath:
		if r.Header.Get(imdsTokenTTLHeader) == "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(s.tokenCode)
		if s.tokenCode == http.StatusOK {
			_, _ = w.Write([]byte("tok-123"))
		}
	case r.Method == http.MethodGet && r.URL.Path == imdsRolesPath:
		s.sawToken = r.Header.Get(imdsTokenHeader) == "tok-123"
		w.WriteHeader(s.rolesCode)
		_, _ = w.Write([]byte(s.roles))
	default:
		w.WriteHeader(http.StatusTeapot)
	}
}

func probeFor(t *testing.T, s *imdsServer) *IMDSProbe {
	t.Helper()
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	p := NewIMDSProbe()
	p.Endpoint = srv.URL
	p.Client.Timeout = 200 * time.Millisecond
	return p
}

// imdsConfig is how a fake metadata service answers.
type imdsConfig struct {
	tokenCode, rolesCode int
	roles                string
	tokenDelay           time.Duration
}

func TestIMDSProbe(t *testing.T) {
	cases := []struct {
		name         string
		srv          imdsConfig
		wantAttached bool
		wantErr      string
		wantToken    bool
	}{
		{"role attached", imdsConfig{tokenCode: 200, rolesCode: 200, roles: "my-role"}, true, "", true},
		{"no role", imdsConfig{tokenCode: 200, rolesCode: 404}, false, "", true},
		{"empty listing", imdsConfig{tokenCode: 200, rolesCode: 200, roles: "  "}, false, "", true},
		{"imdsv1 only", imdsConfig{tokenCode: 403, rolesCode: 200, roles: "my-role"}, true, "", false},
		{"server error", imdsConfig{tokenCode: 200, rolesCode: 500}, false, "HTTP 500", true},
		{"token reply lost, v1 listing answers", imdsConfig{tokenCode: 200, rolesCode: 200, roles: "my-role", tokenDelay: 500 * time.Millisecond}, true, "", false},
		{"token reply lost, listing needs a token", imdsConfig{tokenCode: 200, rolesCode: 401, tokenDelay: 500 * time.Millisecond}, false, "session token", false},
		{"token refused, listing needs a token", imdsConfig{tokenCode: 403, rolesCode: 401}, false, "session token", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := &imdsServer{tokenCode: tc.srv.tokenCode, rolesCode: tc.srv.rolesCode, roles: tc.srv.roles, tokenDelay: tc.srv.tokenDelay}
			attached, err := probeFor(t, s).InstanceRoleAttached(context.Background())
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want %q", err, tc.wantErr)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if attached != tc.wantAttached {
				t.Errorf("attached = %v, want %v", attached, tc.wantAttached)
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.sawToken != tc.wantToken {
				t.Errorf("token sent = %v, want %v", s.sawToken, tc.wantToken)
			}
			// The probe asks for the token and the listing, never a role's
			// credentials.
			for _, p := range s.paths {
				if p != "PUT "+imdsTokenPath && p != "GET "+imdsRolesPath {
					t.Errorf("probe requested %q", p)
				}
			}
		})
	}
}

func TestIMDSProbeUnreachable(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	p := NewIMDSProbe()
	p.Endpoint = "http://" + addr
	attached, err := p.InstanceRoleAttached(context.Background())
	if err != nil || attached {
		t.Fatalf("attached = %v, err = %v; want false, nil off EC2", attached, err)
	}
}

func TestIMDSProbeNoProxy(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	tr, ok := NewIMDSProbe().Client.Transport.(*http.Transport)
	if !ok || tr.Proxy != nil {
		t.Fatal("the metadata client must not use a proxy")
	}
}
