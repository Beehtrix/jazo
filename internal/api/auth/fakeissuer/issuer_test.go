// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package fakeissuer

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"jazo.ai/platform/internal/api/auth"
)

const (
	console  = "http://127.0.0.1:8787"
	callback = console + "/auth/callback/"
)

// realm is a fake issuer behind an HTTP test server, with the console client
// and one persona.
type realm struct {
	iss *Issuer
	srv *httptest.Server
}

func newRealm(t *testing.T) *realm {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	iss := New(key)
	srv := httptest.NewServer(iss.Handler())
	t.Cleanup(srv.Close)
	iss.SetBaseURL(srv.URL)
	iss.RegisterClient([]string{callback}, []string{console + "/"})
	iss.AddPersona("admin", "admin", []string{"/platform-admins"})
	return &realm{iss: iss, srv: srv}
}

func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

var client = &http.Client{CheckRedirect: noRedirect}

func challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// verifierA and verifierB are valid PKCE verifiers (43 characters or more).
const (
	verifierA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	verifierB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

func authParams(redirect, verifier string) url.Values {
	return url.Values{
		"response_type":         {"code"},
		"client_id":             {ClientID},
		"redirect_uri":          {redirect},
		"scope":                 {"openid"},
		"state":                 {"state-1"},
		"code_challenge":        {challenge(verifier)},
		"code_challenge_method": {"S256"},
	}
}

// signIn goes through the sign-in page as persona and returns the redirect.
func (r *realm) signIn(t *testing.T, params url.Values, persona string) *http.Response {
	t.Helper()
	endpoint := r.iss.URL() + "/protocol/openid-connect/auth"
	page, err := client.Get(endpoint + "?" + params.Encode())
	if err != nil {
		t.Fatal(err)
	}
	_ = page.Body.Close()
	if page.StatusCode != http.StatusOK {
		return page
	}
	form := url.Values{}
	for k, v := range params {
		form[k] = v
	}
	form.Set("persona", persona)
	resp, err := client.PostForm(endpoint, form)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp
}

// code signs in as admin with verifier and returns the authorization code.
func (r *realm) code(t *testing.T, verifier string) string {
	t.Helper()
	resp := r.signIn(t, authParams(callback, verifier), "admin")
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("sign-in: status %d, want 302", resp.StatusCode)
	}
	loc, err := url.Parse(resp.Header.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	if got := loc.Scheme + "://" + loc.Host + loc.Path; got != callback {
		t.Fatalf("redirected to %q, want %q", got, callback)
	}
	if loc.Query().Get("state") != "state-1" || loc.Query().Get("code") == "" {
		t.Fatalf("redirect %q: want code and state", loc)
	}
	return loc.Query().Get("code")
}

type tokenAnswer struct {
	status int
	body   map[string]any
}

func (a tokenAnswer) str(k string) string { s, _ := a.body[k].(string); return s }

func (r *realm) token(t *testing.T, form url.Values) tokenAnswer {
	t.Helper()
	resp, err := client.PostForm(r.iss.URL()+"/protocol/openid-connect/token", form)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	a := tokenAnswer{status: resp.StatusCode}
	if err := json.NewDecoder(resp.Body).Decode(&a.body); err != nil {
		t.Fatalf("token answer is not JSON: %v", err)
	}
	return a
}

func exchange(code, redirect, verifier string) url.Values {
	f := url.Values{"grant_type": {"authorization_code"}, "client_id": {ClientID}, "code": {code}, "redirect_uri": {redirect}}
	if verifier != "" {
		f.Set("code_verifier", verifier)
	}
	return f
}

func wantGrantError(t *testing.T, a tokenAnswer) {
	t.Helper()
	if a.status != http.StatusBadRequest || a.str("error") != "invalid_grant" {
		t.Fatalf("got %d %v, want 400 invalid_grant", a.status, a.body)
	}
	if a.str("access_token") != "" {
		t.Fatal("an error answer carries a token")
	}
}

func TestToken_requiresMatchingVerifier(t *testing.T) {
	r := newRealm(t)
	for name, verifier := range map[string]string{"absent": "", "wrong": verifierB, "challenge itself": challenge(verifierA)} {
		t.Run(name, func(t *testing.T) {
			wantGrantError(t, r.token(t, exchange(r.code(t, verifierA), callback, verifier)))
		})
	}
	t.Run("plain method refused at sign-in", func(t *testing.T) {
		p := authParams(callback, verifierA)
		p.Set("code_challenge_method", "plain")
		p.Set("code_challenge", verifierA)
		resp := r.signIn(t, p, "admin")
		loc, _ := url.Parse(resp.Header.Get("Location"))
		if resp.StatusCode != http.StatusFound || loc.Query().Get("error") != "invalid_request" || loc.Query().Get("code") != "" {
			t.Fatalf("got %d %q, want a redirect with error=invalid_request and no code", resp.StatusCode, loc)
		}
	})
	t.Run("matching", func(t *testing.T) {
		if a := r.token(t, exchange(r.code(t, verifierA), callback, verifierA)); a.status != http.StatusOK || a.str("access_token") == "" {
			t.Fatalf("got %d %v, want 200 with an access token", a.status, a.body)
		}
	})
}

func TestToken_codeIsSingleUse(t *testing.T) {
	r := newRealm(t)
	code := r.code(t, verifierA)
	if a := r.token(t, exchange(code, callback, verifierA)); a.status != http.StatusOK {
		t.Fatalf("first exchange: %d %v", a.status, a.body)
	}
	wantGrantError(t, r.token(t, exchange(code, callback, verifierA)))

	// A failed exchange uses the code up too.
	code = r.code(t, verifierA)
	wantGrantError(t, r.token(t, exchange(code, callback, verifierB)))
	wantGrantError(t, r.token(t, exchange(code, callback, verifierA)))
}

func TestToken_redirectURIMustMatch(t *testing.T) {
	r := newRealm(t)
	for _, bad := range []string{
		console + "/auth/callback", console + "/auth/callback/?x=1", console + "/auth/callback/x",
		"http://localhost:8787/auth/callback/", "http://127.0.0.1:9999/auth/callback/", "https://evil.example/auth/callback/", "",
	} {
		t.Run("sign-in "+bad, func(t *testing.T) {
			resp := r.signIn(t, authParams(bad, verifierA), "admin")
			if resp.StatusCode != http.StatusBadRequest || resp.Header.Get("Location") != "" {
				t.Fatalf("got %d Location %q, want 400 and no redirect", resp.StatusCode, resp.Header.Get("Location"))
			}
		})
	}
	t.Run("sign-in with another client", func(t *testing.T) {
		p := authParams(callback, verifierA)
		p.Set("client_id", "open-webui")
		if resp := r.signIn(t, p, "admin"); resp.StatusCode != http.StatusBadRequest || resp.Header.Get("Location") != "" {
			t.Fatalf("got %d, want 400 and no redirect", resp.StatusCode)
		}
	})
	t.Run("exchange with another redirect_uri", func(t *testing.T) {
		wantGrantError(t, r.token(t, exchange(r.code(t, verifierA), console+"/", verifierA)))
	})
	t.Run("exchange with another client", func(t *testing.T) {
		f := exchange(r.code(t, verifierA), callback, verifierA)
		f.Set("client_id", "open-webui")
		if a := r.token(t, f); a.status == http.StatusOK || a.str("access_token") != "" {
			t.Fatalf("got %d %v, want a refusal", a.status, a.body)
		}
	})
}

func (r *realm) signedIn(t *testing.T) tokenAnswer {
	t.Helper()
	a := r.token(t, exchange(r.code(t, verifierA), callback, verifierA))
	if a.status != http.StatusOK || a.str("refresh_token") == "" {
		t.Fatalf("exchange: %d %v", a.status, a.body)
	}
	return a
}

func refresh(tok string) url.Values {
	return url.Values{"grant_type": {"refresh_token"}, "client_id": {ClientID}, "refresh_token": {tok}}
}

func TestRefresh_afterRevokeFails(t *testing.T) {
	r := newRealm(t)
	first := r.signedIn(t)
	again := r.token(t, refresh(first.str("refresh_token")))
	if again.status != http.StatusOK || again.str("access_token") == "" || again.str("refresh_token") == "" {
		t.Fatalf("refresh before revocation: %d %v", again.status, again.body)
	}
	r.iss.Revoke("admin")
	wantGrantError(t, r.token(t, refresh(again.str("refresh_token"))))
	wantGrantError(t, r.token(t, refresh(first.str("refresh_token"))))

	// Signing in again opens a new session that renews.
	next := r.signedIn(t)
	if a := r.token(t, refresh(next.str("refresh_token"))); a.status != http.StatusOK {
		t.Fatalf("refresh of a new session: %d %v", a.status, a.body)
	}
	wantGrantError(t, r.token(t, refresh("not-a-token")))
}

func TestTokens_acceptedByVerifier(t *testing.T) {
	r := newRealm(t)
	v, err := auth.NewOIDCVerifier(context.Background(), r.iss.URL(), r.iss.JWKSURL(), "jazo-api", "jazo-console")
	if err != nil {
		t.Fatal(err)
	}
	a := r.signedIn(t)
	if a.str("token_type") != "Bearer" || a.body["expires_in"] != float64(300) {
		t.Fatalf("token_type %q expires_in %v, want Bearer and 300 s", a.str("token_type"), a.body["expires_in"])
	}
	id, err := v.Verify(context.Background(), a.str("access_token"))
	if err != nil {
		t.Fatalf("access token refused: %v", err)
	}
	if !id.PlatformAdmin || id.Username != "admin" || id.Subject == "" {
		t.Fatalf("identity %+v, want the platform administrator admin", id)
	}
	if a.str("id_token") == "" {
		t.Fatal("no ID token")
	}
	if _, err := v.Verify(context.Background(), a.str("id_token")); err == nil {
		t.Fatal("the ID token is accepted by the API verifier")
	}
	renewed := r.token(t, refresh(a.str("refresh_token")))
	if _, err := v.Verify(context.Background(), renewed.str("access_token")); err != nil {
		t.Fatalf("renewed access token refused: %v", err)
	}
	if !strings.HasPrefix(r.iss.JWKSURL(), r.srv.URL+"/realms/jazo/") {
		t.Fatalf("JWKS URL %q outside the realm", r.iss.JWKSURL())
	}
}
