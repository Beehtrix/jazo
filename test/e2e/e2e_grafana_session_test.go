// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

//go:build e2e

package e2e

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"sort"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	// Lifespan of the access and identity tokens Keycloak gives the client
	// grafana: the realm default (5 min, Keycloak 26.8.2), the client has no
	// lifespan of its own (platform-core/components/keycloak/realm-jazo.yaml).
	grafanaTokenLifespan = 5 * time.Minute
	// Grafana v13.3.0 checks the OAuth token of a session at each request,
	// the check being cached at most until the token expiry minus 10 s
	// (pkg/services/authn/authnimpl/sync/oauth_token_sync.go,
	// getOAuthTokenCacheTTL; oauthtoken.ExpiryDelta): once the lifespan has
	// elapsed after the Keycloak logout, the next request refreshes. The
	// margin covers the clock of the test host against the cluster's.
	grafanaSessionMargin = 30 * time.Second
)

// grafanaSessions is what (g2) leaves to the last step: two Grafana SSO
// sessions of two dedicated members of platform-admins, the Keycloak session
// of the first one ended at ended.
type grafanaSessions struct {
	ended         time.Time
	first, second *cookiejar.Jar
	firstName     string
	secondName    string
	// secondLogin is the Grafana login of the second user: its e-mail
	// address (no login_attribute_path: Grafana falls back to the e-mail).
	secondLogin string
	grafanaPods string
	cleanups    []func() error
	cleaned     bool
}

// cleanup deletes the two dedicated users from Keycloak; it runs once, at
// the last step or when the product steps end.
func (g *grafanaSessions) cleanup(t *testing.T) {
	if g == nil || g.cleaned {
		return
	}
	g.cleaned = true
	for _, c := range g.cleanups {
		if err := c(); err != nil {
			t.Errorf("Grafana sessions: %v", err)
		}
	}
}

// grafanaSessionsOpen (g2-h) opens two Grafana sessions by SSO, each with
// its own cookie jar and its own dedicated user of platform-admins (no
// other step depends on them), then ends the Keycloak sessions of the first
// user only and notes the time. grafanaSessionEnd checks the outcome once
// the tokens have expired.
func grafanaSessionsOpen(t *testing.T, e *productEnv) {
	t.Helper()
	ctx := e.ctx
	kcPassword := e.chat.kcPassword
	if kcPassword == "" {
		var err error
		if kcPassword, err = readSecret(ctx, e, "jazo-auth", "keycloak-admin", "password"); err != nil {
			t.Errorf("(g2-h) %v", err)
			return
		}
	}
	kcUser, err := readSecret(ctx, e, "jazo-auth", "keycloak-admin", "username")
	if err != nil {
		t.Errorf("(g2-h) %v", err)
		return
	}
	adminToken := func() (string, error) {
		tok, err := keycloakAdminToken(context.WithoutCancel(ctx), e, kcUser, kcPassword)
		if err != nil {
			return "", errors.New(redact(err.Error(), kcPassword))
		}
		return tok, nil
	}
	gs := &grafanaSessions{}
	e.grafanaSessions = gs
	pods, err := grafanaPods(ctx, e)
	if err != nil {
		t.Errorf("(g2-h) Grafana pods: %v", err)
		return
	}
	gs.grafanaPods = pods

	type user struct {
		name, email, uid string
		jar              *cookiejar.Jar
	}
	var users [2]user
	for i, prefix := range []string{"e2e-gfsess-a-", "e2e-gfsess-b-"} {
		adm, err := adminToken()
		if err != nil {
			t.Errorf("(g2-h) %v", err)
			return
		}
		suffix, secret := make([]byte, 4), make([]byte, 24)
		if _, err := rand.Read(suffix); err != nil {
			t.Fatal(err)
		}
		if _, err := rand.Read(secret); err != nil {
			t.Fatal(err)
		}
		name := prefix + hex.EncodeToString(suffix)
		password := hex.EncodeToString(secret) + "Aa1!"
		email := name + "@example.org"
		uid, err := createRealmUserIn(ctx, e, adm, name, email, password, "platform-admins")
		if uid != "" {
			gs.cleanups = append(gs.cleanups, func() error {
				tok, err := adminToken()
				if err == nil {
					var st int
					var raw []byte
					st, raw, err = keycloakAdmin(context.WithoutCancel(ctx), e, tok, http.MethodDelete, "/admin/realms/jazo/users/"+uid, nil)
					if err == nil && st/100 != 2 {
						err = fmt.Errorf("status %d: %s", st, truncate(string(raw)))
					}
				}
				if err != nil {
					return fmt.Errorf("delete %s from Keycloak: %v", name, err)
				}
				return nil
			})
		}
		if err != nil {
			t.Errorf("(g2-h) %s", redact(err.Error(), password))
			return
		}
		jar, err := grafanaSSOLogin(ctx, t, e, name, password)
		if err != nil {
			t.Errorf("(g2-h) Grafana SSO login of %s: %s", name, redact(err.Error(), password))
			return
		}
		st, login, err := grafanaCurrentUser(ctx, e, jar)
		if err != nil || st != http.StatusOK || login != email {
			t.Errorf("(g2-h) Grafana session of %s just opened: want 200 and the login %q, got %d %q (%v)", name, email, st, login, err)
			return
		}
		users[i] = user{name: name, email: email, uid: uid, jar: jar}
	}

	// End every Keycloak session of the first user (admin API, Keycloak
	// 26.8.2: POST /admin/realms/{realm}/users/{id}/logout). The second user
	// and every other session of the realm are left alone.
	adm, err := adminToken()
	if err != nil {
		t.Errorf("(g2-h) %v", err)
		return
	}
	st, raw, err := keycloakAdmin(ctx, e, adm, http.MethodPost, "/admin/realms/jazo/users/"+users[0].uid+"/logout", nil)
	if err != nil || st/100 != 2 {
		t.Errorf("(g2-h) end the Keycloak sessions of %s: %d %v: %s", users[0].name, st, err, truncate(string(raw)))
		return
	}
	gs.ended = time.Now()
	gs.first, gs.firstName = users[0].jar, users[0].name
	gs.second, gs.secondName, gs.secondLogin = users[1].jar, users[1].name, users[1].email
	// Not asserted: the access token of the first session is still valid,
	// Grafana accepts it until the token expires.
	st, _, err = grafanaCurrentUser(ctx, e, gs.first)
	t.Logf("(g2-h) Keycloak sessions of %s ended at %s; its Grafana session right after: %d (%v); the check runs at the last step, after %s",
		gs.firstName, gs.ended.Format(time.RFC3339), st, err, grafanaTokenLifespan+grafanaSessionMargin)
}

// grafanaSessionEnd (h, last product step) waits, at most what is left of
// the token lifespan plus the margin since the Keycloak logout of (g2-h),
// then checks that Grafana refuses the session whose Keycloak session ended
// (use_refresh_token: the refresh fails, Grafana revokes its session) and
// still accepts the other one (the refresh succeeds: the views do not break
// every five minutes).
func grafanaSessionEnd(t *testing.T, e *productEnv) {
	gs := e.grafanaSessions
	if gs == nil || gs.ended.IsZero() {
		t.Skip("(g2-h) did not open the two Grafana sessions")
	}
	defer gs.cleanup(t)
	ctx := e.ctx
	if wait := time.Until(gs.ended.Add(grafanaTokenLifespan + grafanaSessionMargin)); wait > 0 {
		t.Logf("(h) waiting %s for the Grafana tokens to expire", wait.Round(time.Second))
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			t.Fatalf("(h) %v while waiting for the Grafana tokens to expire", ctx.Err())
		case <-timer.C:
		}
	}
	// The Grafana base lives in the pod (no persistence): a pod replaced or
	// restarted since (g2) has lost both sessions, and the check below
	// would not mean anything.
	pods, err := grafanaPods(ctx, e)
	if err != nil {
		t.Fatalf("(h) Grafana pods: %v", err)
	}
	if pods != gs.grafanaPods {
		t.Fatalf("(h) Grafana pod replaced or restarted since (g2) (%s -> %s): every Grafana session was lost, the check cannot judge", gs.grafanaPods, pods)
	}

	st, login, err := grafanaCurrentUser(ctx, e, gs.first)
	switch {
	case err != nil:
		t.Errorf("(h) Grafana session of %s: %v", gs.firstName, err)
	case st == http.StatusOK:
		t.Errorf("(h) Grafana session of %s, %s after the end of its Keycloak session: want a refusal, got 200 (%s)",
			gs.firstName, time.Since(gs.ended).Round(time.Second), login)
	case st != http.StatusUnauthorized:
		// A 502 or a 504 of the gateway is not the refusal of a dead session.
		t.Errorf("(h) Grafana session of %s, %s after the end of its Keycloak session: want 401 (or a redirect to /login), got %d",
			gs.firstName, time.Since(gs.ended).Round(time.Second), st)
	default:
		t.Logf("(h) Grafana session of %s, %s after the end of its Keycloak session: refused (%d)",
			gs.firstName, time.Since(gs.ended).Round(time.Second), st)
	}
	st, login, err = grafanaCurrentUser(ctx, e, gs.second)
	if err != nil || st != http.StatusOK || login != gs.secondLogin {
		t.Errorf("(h) Grafana session of %s (Keycloak session alive), past its token lifespan: want 200 and the login %q, got %d %q (%v)",
			gs.secondName, gs.secondLogin, st, login, err)
		return
	}
	t.Logf("(h) Grafana session of %s (Keycloak session alive) still accepted past its token lifespan: the refresh works", gs.secondName)
}

// grafanaCurrentUser calls GET /api/user with the session of jar, without
// following redirects. It returns the status (a 3xx to /login counts as
// 401) and, on 200, the login. A session past token_rotation_interval_minutes
// (10 min) is refused with « session.token.rotate » until the client rotates
// it (pkg/services/authn/clients/session.go, Grafana v13.3.0): the call
// rotates it once, as the Grafana front end does, then retries.
func grafanaCurrentUser(ctx context.Context, e *productEnv, jar *cookiejar.Jar) (int, string, error) {
	c := &http.Client{
		Transport: e.hc.Transport, Jar: jar, Timeout: time.Minute,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	call := func(method, path string) (int, []byte, error) {
		req, err := http.NewRequestWithContext(ctx, method, e.grafanaURL+path, nil)
		if err != nil {
			return 0, nil, err
		}
		req.Header.Set("Accept", "application/json")
		resp, err := c.Do(req)
		if err != nil {
			return 0, nil, errors.New(redact(err.Error()))
		}
		defer func() { _ = resp.Body.Close() }()
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		st := resp.StatusCode
		if st/100 == 3 {
			if !strings.Contains(resp.Header.Get("Location"), "/login") {
				return st, raw, fmt.Errorf("%s %s: redirect to %s", method, path, redact(resp.Header.Get("Location")))
			}
			st = http.StatusUnauthorized
		}
		return st, raw, nil
	}
	st, raw, err := call(http.MethodGet, "/api/user")
	if err == nil && st == http.StatusUnauthorized && strings.Contains(string(raw), "session.token.rotate") {
		rst, _, rerr := call(http.MethodPost, "/api/user/auth-tokens/rotate")
		if rerr != nil {
			return 0, "", rerr
		}
		if rst != http.StatusOK {
			return rst, "", nil
		}
		st, raw, err = call(http.MethodGet, "/api/user")
	}
	if err != nil || st != http.StatusOK {
		return st, "", err
	}
	var u struct {
		Login string `json:"login"`
	}
	if err := json.Unmarshal(raw, &u); err != nil {
		return st, "", fmt.Errorf("GET /api/user: %v", err)
	}
	return st, u.Login, nil
}

// grafanaPods returns the uid and the restart count of each Grafana pod,
// sorted, to tell whether the pod (and its session base) changed.
func grafanaPods(ctx context.Context, e *productEnv) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	list, err := e.kc.Typed.CoreV1().Pods(auditNS).List(ctx, metav1.ListOptions{LabelSelector: "app.kubernetes.io/name=grafana"})
	if err != nil {
		return "", err
	}
	var out []string
	for _, p := range list.Items {
		restarts := int32(0)
		for _, cs := range p.Status.ContainerStatuses {
			if cs.Name == "grafana" {
				restarts = cs.RestartCount
			}
		}
		out = append(out, fmt.Sprintf("%s/%s:%d", p.Name, p.UID, restarts))
	}
	if len(out) == 0 {
		return "", errors.New("no pod app.kubernetes.io/name=grafana in " + auditNS)
	}
	sort.Strings(out)
	return strings.Join(out, ","), nil
}
