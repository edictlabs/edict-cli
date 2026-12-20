package edictcli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"time"

	"github.com/edictlabs/edict-cli/internal/edictcli/auth"
	"github.com/edictlabs/edict-cli/internal/edictcli/hook"
	"github.com/edictlabs/edict-cli/internal/edictcli/lane"
	"github.com/edictlabs/edict-cli/internal/edictcli/mcpclient"
	"github.com/edictlabs/edict-cli/internal/edictcli/mcpsetup"
)

const loginUsage = `Usage:
  edict login  [--url URL] [--no-browser] [--json]
  edict logout [--url URL] [--json]
  edict whoami [--url URL] [--json]

login signs the edict CLI in to Edict in your browser, the same way an
agent's MCP client signs in. Your agents can then use edict to read
status and ask for changes when the Edict MCP tools are not available.
Changes still need a person's approval in the Edict web app; edict cannot
approve anything.

The sign-in is kept in your system's credential store (%s), never
in a file, and is never printed. It renews itself as it is used, for as
long as Edict allows; whoami shows until when. When it lapses, run edict
login again.

Each sign-in is a session named "edict CLI on HOST", with this machine's
short host name and nothing else about it.

logout ends the session on Edict, then deletes the sign-in from this
machine. When Edict cannot end it, logout still deletes the sign-in here
and says so; the session then stays until it expires or is signed out
from Settings in the Edict web app. whoami shows who you are signed in as and
the session's name.

Flags:
      --url URL      Edict origin. Default: $EDICT_URL, else
                     ` + mcpsetup.DefaultBaseURL + `
      --no-browser   Print the sign-in link instead of opening a browser.
                     Open it in a browser on this machine: the browser
                     returns to a local port here.
      --json         Print the result as JSON
  -h, --help         Show this help

Exit codes: 0 on success, 1 on an error, 7 when not signed in (logout
and whoami).
`

// loginHelp is the help text, naming this system's credential store.
func loginHelp() string { return fmt.Sprintf(loginUsage, auth.StoreName) }

// credentials is where the sign-in is kept; tests replace it.
var credentials = auth.System

// now is the clock; tests replace it.
var now = time.Now

type loginFlags struct {
	origin    string
	asJSON    bool
	noBrowser bool
}

func parseLoginFlags(cmd string, args []string, stdout, stderr io.Writer) (loginFlags, int, bool) {
	fs := flag.NewFlagSet("edict "+cmd, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {}
	base := fs.String("url", "", "")
	asJSON := fs.Bool("json", false, "")
	var noBrowser *bool
	if cmd == "login" {
		noBrowser = fs.Bool("no-browser", false, "")
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return loginFlags{}, emit(stdout, loginHelp()), false
		}
		return loginFlags{}, usageError(stderr, loginHelp()), false
	}
	if fs.NArg() > 0 {
		return loginFlags{}, usageError(stderr, fmt.Sprintf("edict %s: unexpected argument %q\n", cmd, fs.Arg(0))), false
	}
	origin, err := reportOrigin(*base)
	if err != nil {
		return loginFlags{}, usageError(stderr, fmt.Sprintf("edict %s: %v\n", cmd, err)), false
	}
	f := loginFlags{origin: origin, asJSON: *asJSON}
	if noBrowser != nil {
		f.noBrowser = *noBrowser
	}
	return f, 0, true
}

// signInState is the --json document for login, logout and whoami.
type signInState struct {
	SignedIn bool   `json:"signed_in"`
	Origin   string `json:"origin"`
	Session  string `json:"session,omitempty"`
	// ServerRevoked is set by logout: whether Edict ended the session.
	ServerRevoked  *bool      `json:"server_session_revoked,omitempty"`
	Email          string     `json:"email,omitempty"`
	Name           string     `json:"name,omitempty"`
	OrgID          string     `json:"org_id,omitempty"`
	UserID         string     `json:"user_id,omitempty"`
	RenewableUntil *time.Time `json:"renewable_until,omitempty"`
}

func stateOf(r auth.Record) signInState {
	id := auth.IdentityOf(r.AccessToken)
	s := signInState{SignedIn: true, Origin: r.Origin, Session: r.Label, Email: id.Email, Name: id.Name, OrgID: id.OrgID, UserID: id.UserID}
	until := r.AccessExpires
	if r.RefreshToken != "" {
		until = r.RefreshExpires
	}
	s.RenewableUntil = &until
	return s
}

func printState(stdout, stderr io.Writer, asJSON bool, s signInState, text string) int {
	if asJSON {
		b, err := json.MarshalIndent(s, "", "  ")
		if err != nil {
			return failure(stderr, "edict: %v\n", err)
		}
		return emit(stdout, string(b)+"\n")
	}
	return emit(stdout, text)
}

func who(s signInState) string {
	s.Name, s.Email = lane.Clean(s.Name), lane.Clean(s.Email)
	switch {
	case s.Email != "" && s.Name != "":
		return s.Name + " <" + s.Email + ">"
	case s.Email != "":
		return s.Email
	case s.Name != "":
		return s.Name
	}
	return "your Edict account"
}

func runLogin(args []string, stdout, stderr io.Writer) int {
	f, code, ok := parseLoginFlags("login", args, stdout, stderr)
	if !ok {
		return code
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	hc := auth.HTTPClient()
	m, err := auth.Discover(ctx, hc, f.origin)
	if err != nil {
		return failure(stderr, "edict login: %v\n", err)
	}
	host, _ := os.Hostname()
	label := auth.SessionLabel(host)
	// Check the credential store first, so a store that cannot keep the
	// result stops sign-in before a session exists on Edict.
	if err := auth.Probe(credentials); err != nil {
		return failure(stderr, "edict login: cannot keep a sign-in on this machine: %v\n", err)
	}
	clientID, err := auth.Register(ctx, hc, m, label, ReleaseVersion)
	if err != nil {
		return failure(stderr, "edict login: %v\n", err)
	}
	cb, err := auth.Listen()
	if err != nil {
		return failure(stderr, "edict login: %v\n", err)
	}
	link, ok := serverLink(cb.AuthorizationURL(m, clientID, f.origin), f.origin)
	if !ok {
		return failure(stderr, "edict login: the sign-in link Edict sent is not a page on %s\n", f.origin)
	}
	opened := false
	if !f.noBrowser {
		opened = openBrowser(link) == nil
	}
	if opened {
		code = emit(stderr, "Opened your browser to sign in to Edict. Waiting for you to finish there...\n")
	} else {
		code = emit(stderr, "Open this link in a browser on this machine to sign in to Edict:\n\n  "+lane.Clean(link)+"\n\nWaiting for you to finish there...\n")
	}
	if code != hook.ExitOK {
		_ = cb.Close()
		return code
	}
	wctx, cancel := context.WithTimeout(ctx, auth.SignInTimeout)
	defer cancel()
	authCode, err := cb.Wait(wctx)
	if err != nil {
		return failure(stderr, "edict login: %v\n", err)
	}
	tokens, err := cb.Exchange(ctx, hc, m, clientID, f.origin, authCode)
	if err != nil {
		return failure(stderr, "edict login: could not finish sign-in: %v\n", err)
	}
	r := auth.NewRecord(f.origin, clientID, tokens, now())
	r.Label = label
	if err := auth.Save(credentials, r); err != nil {
		return failure(stderr, "edict login: signed in, but could not keep the sign-in: %v\n", err)
	}
	s := stateOf(r)
	return printState(stdout, stderr, f.asJSON, s, fmt.Sprintf("Signed in to %s as %s.\n", f.origin, who(s)))
}

func runLogout(args []string, stdout, stderr io.Writer) int {
	f, code, ok := parseLoginFlags("logout", args, stdout, stderr)
	if !ok {
		return code
	}
	s := signInState{Origin: f.origin}
	if _, err := auth.Load(credentials, f.origin); errors.Is(err, auth.ErrSignedOut) {
		return max(printState(stdout, stderr, f.asJSON, s, "Not signed in to "+f.origin+".\n"), lane.ExitSignedOut)
	}
	// End the session on Edict first; the local sign-in goes either way.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ended, unsupported, note := true, false, "Ended the session on Edict.\n"
	var httpErr *mcpclient.HTTPError
	switch err := newMCPClient(f.origin).Delete(ctx, "/api/v1/me/sessions/current"); {
	case err == nil:
	case errors.Is(err, auth.ErrSignedOut), errors.Is(err, mcpclient.ErrUnauthorized):
		// Edict refused the sign-in, so it did not say the session ended;
		// it may still be live.
		ended = false
		note = "Edict did not accept this sign-in, so it could not confirm the session ended. It may still be live: sign it out from Settings in the Edict web app.\n"
	case errors.As(err, &httpErr) && (httpErr.Status == http.StatusNotFound || httpErr.Status == http.StatusMethodNotAllowed):
		// This Edict has no way for a client to end its own session.
		ended, unsupported = false, true
		note = "This Edict cannot end CLI sessions yet: the session stays until it expires or is signed out from Settings in the Edict web app.\n"
	default:
		ended = false
		note = fmt.Sprintf("The session could not be ended on Edict (%v). It may still be live: sign it out from Settings in the Edict web app.\n", err)
	}
	s.ServerRevoked = &ended
	if _, err := auth.Delete(credentials, f.origin); err != nil {
		return failure(stderr, "edict logout: %s could not delete the sign-in from this machine: %v\n", note, err)
	}
	code = printState(stdout, stderr, f.asJSON, s, note+"Signed out of "+f.origin+" on this machine.\n")
	if !ended && !unsupported {
		code = max(code, hook.ExitError)
	}
	return code
}

func runWhoami(args []string, stdout, stderr io.Writer) int {
	f, code, ok := parseLoginFlags("whoami", args, stdout, stderr)
	if !ok {
		return code
	}
	r, err := auth.Load(credentials, f.origin)
	if errors.Is(err, auth.ErrSignedOut) || (err == nil && !signInUsable(r)) {
		return max(printState(stdout, stderr, f.asJSON, signInState{Origin: f.origin},
			"Not signed in to "+f.origin+". Run edict login.\n"), lane.ExitSignedOut)
	}
	if err != nil {
		return failure(stderr, "edict whoami: %v\n", err)
	}
	s := stateOf(r)
	text := fmt.Sprintf("Signed in to %s as %s.\n", f.origin, who(s))
	if s.Session != "" {
		text += "Session: " + s.Session + "\n"
	}
	return printState(stdout, stderr, f.asJSON, s, text)
}

// tokenSource gives the MCP client the stored sign-in for one origin.
type tokenSource struct {
	origin string
}

func (t tokenSource) Token(ctx context.Context) (string, error) {
	return auth.AccessToken(ctx, credentials, auth.HTTPClient(), t.origin, now)
}

func (t tokenSource) Renew(ctx context.Context) (string, error) {
	r, err := auth.Load(credentials, t.origin)
	if err != nil {
		return "", err
	}
	return auth.Renew(ctx, credentials, auth.HTTPClient(), r, now)
}

// newMCPClient returns a client for origin's MCP endpoint that uses the
// stored sign-in.
var newMCPClient = func(origin string) *mcpclient.Client {
	return mcpclient.New(origin+mcpsetup.MCPPath, auth.HTTPClient(), tokenSource{origin: origin})
}

// signInUsable reports whether the record can still make a call: its
// access token is valid, or its refresh token can renew it.
func signInUsable(r auth.Record) bool {
	t := now()
	return t.Before(r.AccessExpires) || (r.RefreshToken != "" && t.Before(r.RefreshExpires))
}
