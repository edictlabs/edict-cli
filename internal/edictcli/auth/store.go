package auth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/edictlabs/edict-cli/internal/edictcli/platform/credstore"
)

var (
	// ErrNotFound means the credential store has no item for the origin.
	ErrNotFound = credstore.ErrNotFound
	// ErrUnavailable means the credential store could not be used.
	ErrUnavailable = credstore.ErrUnavailable
)

// Store keeps one secret per account. The account is the Edict origin, so
// each origin has its own sign-in.
type Store interface {
	Get(account string) ([]byte, error)
	Set(account string, secret []byte) error
	Delete(account string) error
}

// System is this machine's credential store.
var System Store = systemStore{}

// StoreName names the system store, for messages.
const StoreName = credstore.Name

type systemStore struct{}

func (systemStore) Get(account string) ([]byte, error)      { return credstore.Get(account) }
func (systemStore) Set(account string, secret []byte) error { return credstore.Set(account, secret) }
func (systemStore) Delete(account string) error             { return credstore.Delete(account) }

// Record is one sign-in as stored.
type Record struct {
	Origin   string `json:"origin"`
	ClientID string `json:"client_id"`
	// Label is the name the session was registered under.
	Label          string    `json:"label,omitempty"`
	AccessToken    string    `json:"access_token"`
	AccessExpires  time.Time `json:"access_expires"`
	RefreshToken   string    `json:"refresh_token,omitempty"`
	RefreshExpires time.Time `json:"refresh_expires,omitzero"`
}

// NewRecord builds the record for a token reply received at now.
func NewRecord(origin, clientID string, t Tokens, now time.Time) Record {
	r := Record{Origin: origin, ClientID: clientID, AccessToken: t.AccessToken,
		AccessExpires: now.Add(time.Duration(t.ExpiresIn) * time.Second)}
	if t.RefreshToken != "" && t.RefreshTokenExpiresIn > 0 {
		r.RefreshToken = t.RefreshToken
		r.RefreshExpires = now.Add(time.Duration(t.RefreshTokenExpiresIn) * time.Second)
	}
	return r
}

// Load reads the sign-in for origin.
func Load(kc Store, origin string) (Record, error) {
	b, err := kc.Get(origin)
	if errors.Is(err, ErrNotFound) {
		return Record{}, ErrSignedOut
	}
	if err != nil {
		return Record{}, err
	}
	var r Record
	if err := json.Unmarshal(b, &r); err != nil || r.Origin != origin || r.AccessToken == "" {
		return Record{}, errors.New("the saved sign-in is damaged; run edict login")
	}
	return r, nil
}

// Save stores the sign-in as JSON, replacing any earlier one for its
// origin. A sign-in larger than every store holds is refused here, the same
// on every system.
func Save(kc Store, r Record) error {
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if len(raw) > credstore.MaxSecret {
		return fmt.Errorf("%w: the sign-in is %d bytes, more than the %d the credential store holds", ErrUnavailable, len(raw), credstore.MaxSecret)
	}
	return kc.Set(r.Origin, raw)
}

// probeAccount is the item Probe writes and removes.
const probeAccount = "edict-cli-probe"

// Probe writes and removes a test item, so sign-in can stop before it
// starts when the credential store cannot keep the result.
func Probe(kc Store) error {
	if err := kc.Set(probeAccount, []byte(`{"probe":true}`)); err != nil {
		return err
	}
	if err := kc.Delete(probeAccount); err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	return nil
}

// Delete removes the sign-in for origin. It reports whether there was one.
func Delete(kc Store, origin string) (bool, error) {
	err := kc.Delete(origin)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

// renewBefore is how long before expiry an access token is renewed, so a
// call does not start with a token about to lapse.
const renewBefore = time.Minute

// AccessToken returns a usable access token for origin, renewing it with
// the refresh token when it is about to expire.
func AccessToken(ctx context.Context, kc Store, hc *http.Client, origin string, now func() time.Time) (string, error) {
	r, err := Load(kc, origin)
	if err != nil {
		return "", err
	}
	if now().Add(renewBefore).Before(r.AccessExpires) {
		return r.AccessToken, nil
	}
	return Renew(ctx, kc, hc, r, now)
}

// Renew trades the record's refresh token for new tokens and saves them.
//
// The server rotates refresh tokens, and a rotated token is simply refused
// (it does not end the session). So when two edict processes renew at
// once, the one refused waits briefly for the other to save, then uses
// the newer access token, or renews once more with the newer refresh
// token. Only when no newer sign-in appears is the person signed out.
func Renew(ctx context.Context, kc Store, hc *http.Client, r Record, now func() time.Time) (string, error) {
	return renew(ctx, kc, hc, r, now, true)
}

func renew(ctx context.Context, kc Store, hc *http.Client, r Record, now func() time.Time, retry bool) (string, error) {
	if r.RefreshToken == "" || !now().Before(r.RefreshExpires) {
		return "", ErrSignedOut
	}
	m, err := Discover(ctx, hc, r.Origin)
	if err != nil {
		return "", err
	}
	t, err := Refresh(ctx, hc, m, r.ClientID, r.RefreshToken)
	if errors.Is(err, errInvalidGrant) {
		latest, err := newerRecord(ctx, kc, r)
		switch {
		case err != nil:
			return "", err
		case latest == nil:
			return "", ErrSignedOut
		case now().Add(renewBefore).Before(latest.AccessExpires):
			return latest.AccessToken, nil
		case !retry:
			return "", ErrSignedOut
		}
		return renew(ctx, kc, hc, *latest, now, false)
	}
	if err != nil {
		return "", fmt.Errorf("could not renew the Edict sign-in: %w", err)
	}
	next := NewRecord(r.Origin, r.ClientID, t, now())
	next.Label = r.Label
	if err := Save(kc, next); err != nil {
		return "", err
	}
	return next.AccessToken, nil
}

// newerRecord waits up to renewWait for a record with a different refresh
// token than r's, as another edict process saves it. It returns nil when
// none appears.
func newerRecord(ctx context.Context, kc Store, r Record) (*Record, error) {
	deadline := time.Now().Add(renewWait)
	for {
		latest, err := Load(kc, r.Origin)
		switch {
		case err != nil && !errors.Is(err, ErrSignedOut):
			return nil, err
		case err == nil && latest.RefreshToken != r.RefreshToken:
			return &latest, nil
		case time.Now().After(deadline):
			return nil, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// Identity is who a token says it belongs to. It is read from the token
// without checking its signature, for display only; Edict checks the token
// on every call.
type Identity struct {
	Email  string `json:"email,omitempty"`
	Name   string `json:"name,omitempty"`
	OrgID  string `json:"org_id,omitempty"`
	UserID string `json:"user_id,omitempty"`
}

// IdentityOf reads the identity from an access token.
func IdentityOf(accessToken string) Identity {
	var id Identity
	parts := strings.Split(accessToken, ".")
	if len(parts) != 3 {
		return id
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return id
	}
	if json.Unmarshal(payload, &id) != nil {
		return Identity{}
	}
	id.Email, id.Name, id.OrgID, id.UserID = clean(id.Email), clean(id.Name), clean(id.OrgID), clean(id.UserID)
	return id
}
