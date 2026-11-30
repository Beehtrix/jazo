// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// Package authtest is test support: a fake Keycloak realm that signs access
// tokens and serves its signing keys, so that handler and verifier tests need
// neither a cluster nor the network. It must only be imported from tests. The
// realm is a fakeissuer.Issuer behind an httptest server; Token forges tokens
// directly, without the sign-in flow.
//
//	iss := authtest.New(t)
//	v, _ := auth.NewOIDCVerifier(ctx, iss.URL(), iss.JWKSURL(), "jazo-api", "jazo-console")
//	tok := iss.Token(authtest.Groups(authtest.AdminGroup("a")))
//
// By default Token returns what Keycloak issues to the console: an RS256
// access token of the realm, `aud` ["jazo-api","account"], `azp`
// "jazo-console", `typ` "Bearer", valid for five minutes, with no `groups`.
// Options change one claim at a time; SignedBy, AlgHS256 and AlgNone change the
// signature. Issuer.Rotate replaces the signing key, Issuer.Unavailable makes
// the key endpoint fail, Issuer.KeyFetches counts the key endpoint requests.
package authtest

import (
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"jazo.ai/platform/internal/api/auth/fakeissuer"
)

// PlatformAdminGroup is the group path of the platform administrators as
// Keycloak puts it in the token (full path, leading slash).
const PlatformAdminGroup = "/platform-admins"

// AdminGroup is the group of the administrators of tenant, as in a token.
func AdminGroup(tenant string) string { return "/tenants/" + tenant + "/" + tenant + ".admins" }

// ViewerGroup is the group of the viewers of tenant, as in a token.
func ViewerGroup(tenant string) string { return "/tenants/" + tenant + "/" + tenant + ".viewers" }

// Issuer is a fake realm. Create it with New.
type Issuer struct {
	srv  *httptest.Server
	fake *fakeissuer.Issuer

	mu        sync.Mutex
	rotations int
}

// New starts the fake realm; it stops with the test.
func New(t testing.TB) *Issuer {
	t.Helper()
	i := &Issuer{fake: fakeissuer.New(newKey(t))}
	i.srv = httptest.NewServer(i.fake.Handler())
	t.Cleanup(i.srv.Close)
	i.fake.SetBaseURL(i.srv.URL)
	return i
}

func newKey(t testing.TB) *rsa.PrivateKey {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// URL is the issuer (`iss`) of the tokens.
func (i *Issuer) URL() string { return i.fake.URL() }

// JWKSURL is where the signing keys are served.
func (i *Issuer) JWKSURL() string { return i.fake.JWKSURL() }

// Rotate replaces the signing key: the key endpoint serves only the new key,
// and tokens made afterwards carry its new `kid`.
func (i *Issuer) Rotate(t testing.TB) {
	t.Helper()
	k := newKey(t)
	i.mu.Lock()
	defer i.mu.Unlock()
	i.rotations++
	i.fake.SetKey(k, fmt.Sprintf("key-%d", i.rotations))
}

// Unavailable makes the key endpoint answer 503 (true) or work again (false).
func (i *Issuer) Unavailable(down bool) { i.fake.SetUnavailable(down) }

// KeyFetches is the number of requests the key endpoint received.
func (i *Issuer) KeyFetches() int { return i.fake.KeyFetches() }

// NewKey returns a key the realm does not publish, for SignedBy.
func NewKey(t testing.TB) *rsa.PrivateKey { return newKey(t) }

type spec struct {
	claims map[string]any
	alg    string
	key    *rsa.PrivateKey
}

// Option changes a token made by Token.
type Option func(*spec)

// Claim sets (or overrides) any claim; a nil value writes JSON null.
func Claim(name string, v any) Option { return func(s *spec) { s.claims[name] = v } }

// Without removes a claim.
func Without(name string) Option { return func(s *spec) { delete(s.claims, name) } }

// Groups sets the `groups` claim to the given full group paths.
func Groups(paths ...string) Option {
	return Claim("groups", append([]string{}, paths...))
}

// Subject sets `sub`.
func Subject(sub string) Option { return Claim("sub", sub) }

// Username sets `preferred_username`.
func Username(name string) Option { return Claim("preferred_username", name) }

// Audience sets `aud`: a string or a list of strings.
func Audience(aud any) Option { return Claim("aud", aud) }

// AuthorizedParty sets `azp`.
func AuthorizedParty(azp string) Option { return Claim("azp", azp) }

// Type sets `typ` ("Bearer" for access tokens, "ID" for ID tokens).
func Type(typ string) Option { return Claim("typ", typ) }

// IssuerClaim sets `iss`.
func IssuerClaim(iss string) Option { return Claim("iss", iss) }

// Expires sets `exp`.
func Expires(at time.Time) Option { return Claim("exp", at.Unix()) }

// SignedBy signs with key instead of the realm's key (the `kid` stays the
// realm's, as an attacker would copy it).
func SignedBy(key *rsa.PrivateKey) Option { return func(s *spec) { s.key = key } }

// AlgHS256 signs with HMAC-SHA256 using the realm's public key as the secret
// (the classic algorithm-confusion attack).
func AlgHS256() Option { return func(s *spec) { s.alg = "HS256" } }

// AlgNone makes an unsigned token (`alg` "none").
func AlgNone() Option { return func(s *spec) { s.alg = "none" } }

// Token makes a compact JWT.
func (i *Issuer) Token(opts ...Option) string {
	key, kid := i.fake.SigningKey()
	now := time.Now()
	s := &spec{alg: "RS256", key: key, claims: map[string]any{
		"iss":                i.URL(),
		"sub":                "user-1",
		"preferred_username": "alice",
		"aud":                []string{"jazo-api", "account"},
		"azp":                "jazo-console",
		"typ":                "Bearer",
		"iat":                now.Unix(),
		"exp":                now.Add(5 * time.Minute).Unix(),
	}}
	for _, o := range opts {
		o(s)
	}
	header, _ := json.Marshal(map[string]string{"alg": s.alg, "typ": "JWT", "kid": kid})
	payload, _ := json.Marshal(s.claims)
	signing := b64(header) + "." + b64(payload)
	switch s.alg {
	case "none":
		return signing + "."
	case "HS256":
		der, _ := x509.MarshalPKIXPublicKey(&key.PublicKey)
		mac := hmac.New(sha256.New, der)
		mac.Write([]byte(signing))
		return signing + "." + b64(mac.Sum(nil))
	}
	sum := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, s.key, crypto.SHA256, sum[:])
	if err != nil {
		panic(err) // a test setup error, not a runtime path
	}
	return signing + "." + b64(sig)
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }
