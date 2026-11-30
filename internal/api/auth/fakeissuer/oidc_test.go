// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package fakeissuer

import (
	"crypto/rand"
	"crypto/rsa"
	"html"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRefresh_olderTokenStaysValid(t *testing.T) {
	r := newRealm(t)
	first := r.signedIn(t)
	second := r.token(t, refresh(first.str("refresh_token")))
	if second.status != http.StatusOK || second.str("refresh_token") == first.str("refresh_token") {
		t.Fatalf("refresh: %d %v, want 200 with a new refresh token", second.status, second.body)
	}
	// No rotation (Keycloak's default, "Revoke Refresh Token" off): the
	// older token of a live session still renews.
	if a := r.token(t, refresh(first.str("refresh_token"))); a.status != http.StatusOK {
		t.Fatalf("older refresh token of a live session: %d %v, want 200", a.status, a.body)
	}
}

func TestIssuer_purgesExpired(t *testing.T) {
	r := newRealm(t)
	now := time.Now()
	var mu sync.Mutex
	r.iss.mu.Lock()
	r.iss.now = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	r.iss.mu.Unlock()
	advance := func(d time.Duration) { mu.Lock(); now = now.Add(d); mu.Unlock() }

	for range 5 {
		r.signedIn(t) // a session, a used code, a refresh token each
		_ = r.code(t, verifierA)
	}
	r.iss.Revoke("admin")
	advance(sessionLifetime + time.Minute)
	r.signedIn(t)
	r.iss.mu.Lock()
	defer r.iss.mu.Unlock()
	if len(r.iss.sessions) != 1 || len(r.iss.refresh) != 1 || len(r.iss.codes) != 0 {
		t.Fatalf("after expiry: %d sessions, %d refresh tokens, %d codes; want 1, 1, 0",
			len(r.iss.sessions), len(r.iss.refresh), len(r.iss.codes))
	}
}

func logoutURL(r *realm, params url.Values) string {
	return r.iss.URL() + "/protocol/openid-connect/logout?" + params.Encode()
}

func TestLogout_onlyRegisteredRedirect(t *testing.T) {
	r := newRealm(t)
	get := func(t *testing.T, params url.Values) *http.Response {
		t.Helper()
		resp, err := client.Get(logoutURL(r, params))
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp
	}
	for _, bad := range []string{"https://evil.example/", console + "/x", console, callback} {
		resp := get(t, url.Values{"client_id": {ClientID}, "post_logout_redirect_uri": {bad}})
		if resp.StatusCode != http.StatusBadRequest || resp.Header.Get("Location") != "" {
			t.Errorf("post_logout_redirect_uri %q: %d Location %q, want 400 and no redirect", bad, resp.StatusCode, resp.Header.Get("Location"))
		}
	}
	other, _ := rsa.GenerateKey(rand.Reader, 2048)
	forged := New(other)
	forged.SetBaseURL(r.srv.URL)
	forged.mu.Lock()
	badHint := forged.sign(map[string]any{"sid": "x", "aud": ClientID})
	forged.mu.Unlock()
	if resp := get(t, url.Values{"id_token_hint": {badHint}, "post_logout_redirect_uri": {console + "/"}}); resp.StatusCode != http.StatusBadRequest || resp.Header.Get("Location") != "" {
		t.Errorf("id_token_hint of another key: %d, want 400 and no redirect", resp.StatusCode)
	}
	if resp := get(t, url.Values{"id_token_hint": {"garbage"}}); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("malformed id_token_hint: %d, want 400", resp.StatusCode)
	}

	a := r.signedIn(t)
	resp := get(t, url.Values{"id_token_hint": {a.str("id_token")}, "post_logout_redirect_uri": {console + "/"}, "state": {"s2"}})
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != console+"/?state=s2" {
		t.Fatalf("registered logout: %d %q, want 302 to %s/?state=s2", resp.StatusCode, resp.Header.Get("Location"), console)
	}
	wantGrantError(t, r.token(t, refresh(a.str("refresh_token"))))
}

func TestAuth_stateIsEscaped(t *testing.T) {
	r := newRealm(t)
	const state = `"><script>window.__xss=1</script>`
	p := authParams(callback, verifierA)
	p.Set("state", state)
	resp, err := client.Get(r.iss.URL() + "/protocol/openid-connect/auth?" + p.Encode())
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if strings.Contains(string(body), "<script>") || !strings.Contains(string(body), html.EscapeString(state)) {
		t.Fatalf("sign-in page does not escape state:\n%s", body)
	}
	back := r.signIn(t, p, "admin")
	loc, _ := url.Parse(back.Header.Get("Location"))
	if loc.Query().Get("state") != state {
		t.Fatalf("state in the redirect: %q, want %q", loc.Query().Get("state"), state)
	}
}

func TestAuth_promptNoneWithoutSession(t *testing.T) {
	r := newRealm(t)
	p := authParams(callback, verifierA)
	p.Set("prompt", "none")
	resp, err := client.Get(r.iss.URL() + "/protocol/openid-connect/auth?" + p.Encode())
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	loc, _ := url.Parse(resp.Header.Get("Location"))
	if resp.StatusCode != http.StatusFound || loc.Scheme+"://"+loc.Host+loc.Path != callback ||
		loc.Query().Get("error") != "login_required" || loc.Query().Get("state") != "state-1" || loc.Query().Get("code") != "" {
		t.Fatalf("got %d %q, want a redirect to the callback with error=login_required and the state", resp.StatusCode, loc)
	}
}

func TestToken_unavailable(t *testing.T) {
	r := newRealm(t)
	r.iss.SetTokenUnavailable(true)
	req, _ := http.NewRequest(http.MethodPost, r.iss.URL()+"/protocol/openid-connect/token",
		strings.NewReader(refresh("x").Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", console)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable || resp.Header.Get("Access-Control-Allow-Origin") != console {
		t.Fatalf("token while down: %d ACAO %q, want 503 readable by the console", resp.StatusCode, resp.Header.Get("Access-Control-Allow-Origin"))
	}
	r.iss.Reset()
	r.iss.AddPersona("admin", "admin", nil)
	r.signedIn(t)
}

// A reset between the session check and the issue of the code used to
// dereference a nil session; sign-ins racing resets must never break a
// connection (run with -race).
func TestAuth_resetDuringSignIn(t *testing.T) {
	r := newRealm(t)
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				r.iss.Reset()
				r.iss.AddPersona("admin", "admin", nil)
			}
		}
	}()
	jar := &cookieJar{}
	c := &http.Client{CheckRedirect: noRedirect, Jar: jar}
	endpoint := r.iss.URL() + "/protocol/openid-connect/auth"
	p := authParams(callback, verifierA)
	for n := 0; n < 300; n++ {
		form := url.Values{}
		for k, v := range p {
			form[k] = v
		}
		form.Set("persona", "admin")
		if resp, err := c.PostForm(endpoint, form); err != nil {
			t.Fatalf("sign-in %d: %v", n, err)
		} else {
			_ = resp.Body.Close()
		}
		if resp, err := c.Get(endpoint + "?" + p.Encode()); err != nil {
			t.Fatalf("silent sign-in %d: %v", n, err)
		} else {
			_ = resp.Body.Close()
		}
	}
	close(stop)
	wg.Wait()
}

// cookieJar keeps the session cookie of the realm.
type cookieJar struct {
	mu sync.Mutex
	c  []*http.Cookie
}

func (j *cookieJar) SetCookies(_ *url.URL, cs []*http.Cookie) {
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, c := range cs {
		if c.MaxAge >= 0 {
			j.c = []*http.Cookie{c}
		}
	}
}

func (j *cookieJar) Cookies(*url.URL) []*http.Cookie {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.c
}
