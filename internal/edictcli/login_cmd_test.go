package edictcli

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/edictlabs/edict-cli/internal/edictcli/auth"
	"github.com/edictlabs/edict-cli/internal/edictcli/lane"
)

type memStore struct {
	mu    sync.Mutex
	items map[string][]byte
}

func (m *memStore) Get(a string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if v, ok := m.items[a]; ok {
		return v, nil
	}
	return nil, auth.ErrNotFound
}

func (m *memStore) Set(a string, s []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.items[a] = append([]byte(nil), s...)
	return nil
}

func (m *memStore) Delete(a string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.items[a]; !ok {
		return auth.ErrNotFound
	}
	delete(m.items, a)
	return nil
}

// signOut is how the fake Edict answers DELETE /api/v1/me/sessions/current,
// and how many times it was called with a bearer token.
var signOut struct {
	mu     sync.Mutex
	status int
	calls  int
}

// fakeEdict is the sign-in part of an Edict origin. It records the
// session label the CLI registered with.
func fakeEdict(t *testing.T) (*httptest.Server, *string) {
	t.Helper()
	var label string
	var challenge string
	mux := http.NewServeMux()
	s := httptest.NewServer(mux)
	t.Cleanup(s.Close)
	mux.HandleFunc("GET /.well-known/oauth-authorization-server", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"issuer": s.URL, "authorization_endpoint": s.URL + "/authorize",
			"token_endpoint": s.URL + "/token", "registration_endpoint": s.URL + "/register"})
	})
	mux.HandleFunc("POST /register", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ClientName string `json:"client_name"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		label = req.ClientName
		_, _ = w.Write([]byte(`{"client_id":"cli-1"}`))
	})
	mux.HandleFunc("GET /authorize", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		challenge = q.Get("code_challenge")
		http.Redirect(w, r, q.Get("redirect_uri")+"?code=c1&state="+q.Get("state"), http.StatusFound)
	})
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
		if r.Form.Get("code") != "c1" || base64.RawURLEncoding.EncodeToString(sum[:]) != challenge {
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		payload, _ := json.Marshal(map[string]string{"email": "dev@example.com", "name": "Dev", "org_id": "org-1"})
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "e30." + base64.RawURLEncoding.EncodeToString(payload) + ".s",
			"token_type": "Bearer", "expires_in": 28800, "refresh_token": "r1", "refresh_token_expires_in": 2592000})
	})
	mux.HandleFunc("DELETE /api/v1/me/sessions/current", func(w http.ResponseWriter, r *http.Request) {
		signOut.mu.Lock()
		defer signOut.mu.Unlock()
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer e30.") {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		signOut.calls++
		w.WriteHeader(signOut.status)
	})
	signOut.mu.Lock()
	signOut.status, signOut.calls = http.StatusNoContent, 0
	signOut.mu.Unlock()
	return s, &label
}

func useMemStore(t *testing.T) *memStore {
	t.Helper()
	kc := &memStore{items: map[string][]byte{}}
	old := credentials
	credentials = kc
	t.Cleanup(func() { credentials = old })
	return kc
}

func fakeBrowser(t *testing.T) *[]string {
	t.Helper()
	var opened []string
	old := openBrowser
	openBrowser = func(link string) error {
		opened = append(opened, link)
		go func() {
			if resp, err := http.Get(link); err == nil {
				_ = resp.Body.Close()
			}
		}()
		return nil
	}
	t.Cleanup(func() { openBrowser = old })
	return &opened
}

func TestLoginWhoamiLogout(t *testing.T) {
	isolate(t)
	kc := useMemStore(t)
	opened := fakeBrowser(t)
	s, label := fakeEdict(t)

	code, out, errOut := runCLI([]string{"login", "--url", s.URL}, "")
	if code != 0 || !strings.Contains(out, "Signed in to "+s.URL+" as Dev <dev@example.com>.") || len(*opened) != 1 ||
		!strings.Contains(errOut, "Opened your browser") {
		t.Fatalf("login: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if !strings.HasPrefix(*label, "edict CLI") {
		t.Errorf("registered as %q", *label)
	}
	var rec auth.Record
	if err := json.Unmarshal(kc.items[s.URL], &rec); err != nil || rec.AccessToken == "" {
		t.Fatalf("stored sign-in: %v", err)
	}
	// The tokens never reach any output, JSON included.
	leaked := func(cmd, text string) {
		t.Helper()
		for _, secret := range []string{rec.AccessToken, rec.RefreshToken, strings.Split(rec.AccessToken, ".")[1]} {
			if strings.Contains(text, secret) {
				t.Errorf("%s printed a token: %q", cmd, text)
			}
		}
	}
	leaked("login", out+errOut)
	_, jsonOut, jsonErr := runCLI([]string{"whoami", "--url", s.URL, "--json"}, "")
	leaked("whoami --json", jsonOut+jsonErr)

	code, out, _ = runCLI([]string{"whoami", "--url", s.URL, "--json"}, "")
	var st struct {
		SignedIn bool   `json:"signed_in"`
		Email    string `json:"email"`
		Session  string `json:"session"`
	}
	if err := json.Unmarshal([]byte(out), &st); err != nil || code != 0 || !st.SignedIn || st.Email != "dev@example.com" || st.Session != *label {
		t.Fatalf("whoami: exit %d, %q, %v", code, out, err)
	}

	code, out, errOut = runCLI([]string{"logout", "--url", s.URL, "--json"}, "")
	leaked("logout --json", out+errOut)
	if calls := signOutCalls(); code != 0 || !strings.Contains(out, `"server_session_revoked": true`) || len(kc.items) != 0 || calls != 1 {
		t.Fatalf("logout: exit %d, %q, server calls %d", code, out, calls)
	}
	if code, out, _ = runCLI([]string{"whoami", "--url", s.URL}, ""); code != lane.ExitSignedOut || !strings.Contains(out, "Not signed in") {
		t.Errorf("whoami after logout: exit %d, %q", code, out)
	}
	if code, _, _ = runCLI([]string{"logout", "--url", s.URL}, ""); code != lane.ExitSignedOut {
		t.Errorf("second logout: exit %d", code)
	}
}

func TestLoginNoBrowserPrintsLink(t *testing.T) {
	isolate(t)
	useMemStore(t)
	opened := fakeBrowser(t)
	s, _ := fakeEdict(t)
	// Follow the printed link as the person would.
	pr := &linkFollower{}
	code := Run([]string{"login", "--url", s.URL, "--no-browser"}, strings.NewReader(""), &strings.Builder{}, pr)
	if code != 0 || len(*opened) != 0 {
		t.Fatalf("exit %d, opened %v", code, *opened)
	}
}

// linkFollower is a stderr that opens the sign-in link printed to it.
type linkFollower struct{ out strings.Builder }

func (l *linkFollower) Write(p []byte) (int, error) {
	for line := range strings.Lines(string(p)) {
		if link := strings.TrimSpace(line); strings.HasPrefix(link, "http://127.0.0.1") {
			go func() {
				if resp, err := http.Get(link); err == nil {
					_ = resp.Body.Close()
				}
			}()
		}
	}
	return l.out.Write(p)
}

func TestWhoamiExpiredSignIn(t *testing.T) {
	isolate(t)
	kc := useMemStore(t)
	r := auth.Record{Origin: "https://platform.edictlabs.ai", ClientID: "c", AccessToken: "a",
		AccessExpires: time.Now().Add(-time.Hour), RefreshToken: "r", RefreshExpires: time.Now().Add(-time.Minute)}
	if err := auth.Save(kc, r); err != nil {
		t.Fatal(err)
	}
	if code, out, _ := runCLI([]string{"whoami"}, ""); code != lane.ExitSignedOut || !strings.Contains(out, "edict login") {
		t.Errorf("exit %d, %q", code, out)
	}
}

func TestLoginUsage(t *testing.T) {
	isolate(t)
	useMemStore(t)
	for _, tc := range []struct {
		args   []string
		code   int
		stderr string
	}{
		{[]string{"login", "--url", "http://example.com"}, 1, "must use https"},
		{[]string{"logout", "extra"}, 1, "unexpected argument"},
		{[]string{"whoami", "--no-browser"}, 1, "flag provided but not defined"},
	} {
		if code, _, errOut := runCLI(tc.args, ""); code != tc.code || !strings.Contains(errOut, tc.stderr) {
			t.Errorf("%v: exit %d, stderr %q", tc.args, code, errOut)
		}
	}
	if code, out, _ := runCLI([]string{"login", "--help"}, ""); code != 0 || !strings.Contains(out, "credential store") {
		t.Errorf("help: %d %q", code, out)
	}
}

func TestLogoutWhenEdictCannotEndTheSession(t *testing.T) {
	isolate(t)
	kc := useMemStore(t)
	fakeBrowser(t)
	s, _ := fakeEdict(t)
	if code, _, _ := runCLI([]string{"login", "--url", s.URL}, ""); code != 0 {
		t.Fatal("login failed")
	}
	signOut.mu.Lock()
	signOut.status = http.StatusInternalServerError
	signOut.mu.Unlock()
	code, out, _ := runCLI([]string{"logout", "--url", s.URL}, "")
	if code != 1 || !strings.Contains(out, "could not be ended on Edict") || !strings.Contains(out, "Signed out of") || len(kc.items) != 0 {
		t.Fatalf("exit %d, %q, items %d", code, out, len(kc.items))
	}
}

// unwritableStore reads but cannot keep anything.
type unwritableStore struct{ memStore }

func (*unwritableStore) Set(string, []byte) error { return auth.ErrUnavailable }

func TestLoginStopsBeforeSigningInWhenTheStoreCannotKeepIt(t *testing.T) {
	isolate(t)
	opened := fakeBrowser(t)
	s, label := fakeEdict(t)
	old := credentials
	credentials = &unwritableStore{memStore{items: map[string][]byte{}}}
	t.Cleanup(func() { credentials = old })
	code, _, errOut := runCLI([]string{"login", "--url", s.URL}, "")
	if code != 1 || !strings.Contains(errOut, "cannot keep a sign-in") || len(*opened) != 0 || *label != "" {
		t.Fatalf("exit %d, stderr %q, opened %v, registered %q", code, errOut, *opened, *label)
	}
}

// An Edict without the sign-out endpoint (404): the local sign-in goes,
// logout says the server session stays, and it succeeds.
func TestLogoutWhenEdictCannotEndSessionsYet(t *testing.T) {
	isolate(t)
	kc := useMemStore(t)
	fakeBrowser(t)
	s, _ := fakeEdict(t)
	if code, _, _ := runCLI([]string{"login", "--url", s.URL}, ""); code != 0 {
		t.Fatal("login failed")
	}
	signOut.mu.Lock()
	signOut.status = http.StatusNotFound
	signOut.mu.Unlock()
	code, out, _ := runCLI([]string{"logout", "--url", s.URL, "--json"}, "")
	if code != 0 || !strings.Contains(out, `"server_session_revoked": false`) || len(kc.items) != 0 {
		t.Fatalf("json: exit %d, %q", code, out)
	}
	if code, _, _ := runCLI([]string{"login", "--url", s.URL}, ""); code != 0 {
		t.Fatal("login failed")
	}
	code, out, _ = runCLI([]string{"logout", "--url", s.URL}, "")
	if code != 0 || !strings.Contains(out, "cannot end CLI sessions yet") || !strings.Contains(out, "signed out from Settings") {
		t.Fatalf("text: exit %d, %q", code, out)
	}
}

// signOutCalls reads the fake's call count under its lock.
func signOutCalls() int {
	signOut.mu.Lock()
	defer signOut.mu.Unlock()
	return signOut.calls
}

// A 401 from the sign-out call does not confirm the session ended: logout
// says it may still be live, reports it, and exits 1.
func TestLogoutWhenEdictRefusesTheSignIn(t *testing.T) {
	isolate(t)
	kc := useMemStore(t)
	fakeBrowser(t)
	s, _ := fakeEdict(t)
	if code, _, _ := runCLI([]string{"login", "--url", s.URL}, ""); code != 0 {
		t.Fatal("login failed")
	}
	signOut.mu.Lock()
	signOut.status = http.StatusUnauthorized
	signOut.mu.Unlock()
	code, out, _ := runCLI([]string{"logout", "--url", s.URL, "--json"}, "")
	if code != 1 || !strings.Contains(out, `"server_session_revoked": false`) || len(kc.items) != 0 {
		t.Fatalf("exit %d, %q, items %d", code, out, len(kc.items))
	}
	if code, _, _ := runCLI([]string{"login", "--url", s.URL}, ""); code != 0 {
		t.Fatal("login failed")
	}
	code, out, _ = runCLI([]string{"logout", "--url", s.URL}, "")
	if code != 1 || !strings.Contains(out, "may still be live") || !strings.Contains(out, "Settings") {
		t.Fatalf("text: exit %d, %q", code, out)
	}
}
