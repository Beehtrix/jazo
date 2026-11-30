// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// Package fakeissuer is a fake Keycloak realm `jazo` that speaks enough of
// OpenID Connect for the console (oidc-client-ts) and for the verifier of
// jazo-api: authorization code with PKCE S256 for the public client
// `jazo-console`, refresh token, logout and signing keys, under
// /realms/jazo/protocol/openid-connect/. Its users are personas declared by
// the caller, chosen on a sign-in page without password.
//
// It is closed development support (D42): only cmd/jazo-api-dev, authtest and
// tests import it (test/policy checks it), it is never built into jazo-api or
// its image, and jazo-api-dev serves it on a loopback address only.
//
//	iss := fakeissuer.New(key)
//	iss.SetBaseURL("https://127.0.0.1:8788")
//	iss.RegisterClient([]string{"http://127.0.0.1:8787/auth/callback/"}, []string{"http://127.0.0.1:8787/"})
//	iss.AddPersona("admin", "admin", []string{"/platform-admins"})
//	http.ListenAndServeTLS(…, iss.Handler())
//
// Access tokens are those Keycloak issues to the console: RS256, `aud`
// ["jazo-api","account"], `azp` "jazo-console", `typ` "Bearer", the persona's
// `groups`; ID tokens have `aud` "jazo-console" and `typ` "ID".
package fakeissuer

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	// ClientID is the only client of the realm: the console.
	ClientID = "jazo-console"
	// Realm is the name of the realm in its URL.
	Realm = "jazo"
	// DefaultTokenLifetime is the lifetime of an access token (D36).
	DefaultTokenLifetime = 5 * time.Minute
	// sessionLifetime bounds a session and its refresh tokens (Keycloak's
	// SSO Session Idle default).
	sessionLifetime = 30 * time.Minute
	// codeLifetime bounds an authorization code (Keycloak's default).
	codeLifetime = time.Minute
)

// Persona is a user of the realm.
type Persona struct {
	ID       string
	Username string
	Groups   []string
}

// Issuer is the fake realm. Create it with New; it is safe for concurrent use.
type Issuer struct {
	mu          sync.Mutex
	key         *rsa.PrivateKey
	kid         string
	base        string
	unavailable bool
	fetches     int
	lifetime    time.Duration
	personas    []Persona
	redirects   []string
	logouts     []string
	codes       map[string]grant
	sessions    map[string]*session
	refresh     map[string]string // refresh token -> session id
	tokenDown   bool
	// now is the clock; nil means time.Now (tests set it).
	now func() time.Time
}

// grant is what an authorization code stands for.
type grant struct {
	persona, redirect, challenge, nonce, session string
	openid                                       bool
	expires                                      time.Time
}

type session struct {
	persona string
	expires time.Time
	ended   bool
}

// New returns a realm that signs with key (kid "key-0"), with no persona and
// no registered redirect URI. Its base URL must be set (SetBaseURL) before
// it issues tokens.
func New(key *rsa.PrivateKey) *Issuer {
	i := &Issuer{key: key, kid: "key-0"}
	i.Reset()
	return i
}

// Reset removes the personas, the sessions, the codes and the revocations,
// restores the default token lifetime and brings the token endpoint back; the key, the base URL and the
// registered client stay.
func (i *Issuer) Reset() {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.lifetime = DefaultTokenLifetime
	i.tokenDown = false
	i.personas = nil
	i.codes = map[string]grant{}
	i.sessions = map[string]*session{}
	i.refresh = map[string]string{}
}

// SetBaseURL sets the origin the realm is served at (scheme://host:port).
func (i *Issuer) SetBaseURL(origin string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.base = strings.TrimSuffix(origin, "/")
}

// URL is the issuer of the tokens (`iss`): the URL of the realm.
func (i *Issuer) URL() string {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.realmURL()
}

func (i *Issuer) realmURL() string { return i.base + "/realms/" + Realm }

// JWKSURL is where the signing keys are served.
func (i *Issuer) JWKSURL() string { return i.URL() + "/protocol/openid-connect/certs" }

// RegisterClient sets the exact redirect URIs of the console client: those
// accepted after sign-in, and those accepted after logout. The origins of the
// first list are the web origins allowed to call the token endpoint (CORS).
func (i *Issuer) RegisterClient(redirectURIs, postLogoutRedirectURIs []string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.redirects = slices.Clone(redirectURIs)
	i.logouts = slices.Clone(postLogoutRedirectURIs)
}

// AddPersona declares a user, offered on the sign-in page in the order of the
// calls; a persona with the same id is replaced.
func (i *Issuer) AddPersona(id, username string, groups []string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	p := Persona{ID: id, Username: username, Groups: slices.Clone(groups)}
	if n := slices.IndexFunc(i.personas, func(q Persona) bool { return q.ID == id }); n >= 0 {
		i.personas[n] = p
		return
	}
	i.personas = append(i.personas, p)
}

// SetTokenLifetime sets the lifetime of the access tokens issued from now on.
func (i *Issuer) SetTokenLifetime(d time.Duration) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.lifetime = d
}

// Revoke ends every session of the persona id, as an administrator would in
// Keycloak: the next renewal fails, and the sign-in page is shown again.
// Access tokens already issued stay valid until they expire.
func (i *Issuer) Revoke(id string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	for _, s := range i.sessions {
		if s.persona == id {
			s.ended = true
		}
	}
}

// Personas lists the declared personas, in the order of the sign-in page.
func (i *Issuer) Personas() []Persona {
	i.mu.Lock()
	defer i.mu.Unlock()
	out := make([]Persona, len(i.personas))
	for n, p := range i.personas {
		out[n] = Persona{ID: p.ID, Username: p.Username, Groups: slices.Clone(p.Groups)}
	}
	return out
}

// SetTokenUnavailable makes the token endpoint answer 503 (true), as a
// stopped Keycloak behind the gateway would, or work again (false); Reset
// brings it back too.
func (i *Issuer) SetTokenUnavailable(down bool) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.tokenDown = down
}

// SetKey replaces the signing key: the key endpoint serves only the new one,
// and tokens made afterwards carry kid.
func (i *Issuer) SetKey(key *rsa.PrivateKey, kid string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.key, i.kid = key, kid
}

// SigningKey returns the current signing key and its kid.
func (i *Issuer) SigningKey() (*rsa.PrivateKey, string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.key, i.kid
}

// SetUnavailable makes the key endpoint answer 503 (true) or work (false).
func (i *Issuer) SetUnavailable(down bool) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.unavailable = down
}

// KeyFetches is the number of requests the key endpoint received.
func (i *Issuer) KeyFetches() int {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.fetches
}

// clock is the current time; i.mu must be held.
func (i *Issuer) clock() time.Time {
	if i.now != nil {
		return i.now()
	}
	return time.Now()
}

// purge drops the expired codes, the ended or expired sessions and the
// refresh tokens of sessions that are gone, so that a long development
// session does not grow; i.mu must be held. It runs at each issue.
func (i *Issuer) purge(now time.Time) {
	for c, g := range i.codes {
		if !now.Before(g.expires) {
			delete(i.codes, c)
		}
	}
	for id := range i.sessions {
		if _, live := i.liveSession(id, now); !live {
			delete(i.sessions, id)
		}
	}
	for t, sid := range i.refresh {
		if _, ok := i.sessions[sid]; !ok {
			delete(i.refresh, t)
		}
	}
}

func (i *Issuer) persona(id string) (Persona, bool) {
	n := slices.IndexFunc(i.personas, func(p Persona) bool { return p.ID == id })
	if n < 0 {
		return Persona{}, false
	}
	return i.personas[n], true
}

// liveSession returns the session id when it exists, has not ended or expired,
// and its persona is still declared; i.mu must be held.
func (i *Issuer) liveSession(id string, now time.Time) (*session, bool) {
	s, ok := i.sessions[id]
	if !ok || s.ended || !now.Before(s.expires) {
		return nil, false
	}
	if _, ok := i.persona(s.persona); !ok {
		return nil, false
	}
	return s, true
}

// tokens issues the answer of the token endpoint for session sid; i.mu must
// be held. Refresh tokens are not rotated (Keycloak's default, "Revoke Refresh
// Token" off): an older one stays valid as long as its session lives.
func (i *Issuer) tokens(sid string, s *session, openid bool, nonce string, now time.Time) map[string]any {
	i.purge(now)
	p, _ := i.persona(s.persona)
	common := map[string]any{
		"iss":                i.realmURL(),
		"sub":                p.ID,
		"preferred_username": p.Username,
		"azp":                ClientID,
		"sid":                sid,
		"iat":                now.Unix(),
		"exp":                now.Add(i.lifetime).Unix(),
	}
	access := clone(common)
	access["aud"] = []string{"jazo-api", "account"}
	access["typ"] = "Bearer"
	access["scope"] = "openid profile email"
	if p.Groups != nil {
		access["groups"] = slices.Clone(p.Groups)
	}
	refresh := randomToken()
	i.refresh[refresh] = sid
	out := map[string]any{
		"access_token":       i.sign(access),
		"token_type":         "Bearer",
		"expires_in":         int(i.lifetime / time.Second),
		"refresh_token":      refresh,
		"refresh_expires_in": int(s.expires.Sub(now) / time.Second),
		"session_state":      sid,
		"scope":              "openid profile email",
	}
	if openid {
		id := clone(common)
		id["aud"] = ClientID
		id["typ"] = "ID"
		if nonce != "" {
			id["nonce"] = nonce
		}
		out["id_token"] = i.sign(id)
	}
	return out
}

func clone(m map[string]any) map[string]any {
	c := make(map[string]any, len(m))
	for k, v := range m {
		c[k] = v
	}
	return c
}

// sign makes an RS256 compact JWT with the realm key; i.mu must be held.
func (i *Issuer) sign(claims map[string]any) string {
	header, _ := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT", "kid": i.kid})
	payload, _ := json.Marshal(claims)
	signing := b64(header) + "." + b64(payload)
	sum := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, i.key, crypto.SHA256, sum[:])
	if err != nil {
		panic(err) // a key that cannot sign is a setup error
	}
	return signing + "." + b64(sig)
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// randomToken is an opaque, unguessable value (code, session, refresh token).
func randomToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return b64(b)
}
