// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"jazo.ai/platform/internal/api/auth"
)

func do(t *testing.T, h http.Handler, method, path string, body string, hdr map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func errorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q, want application/json (body %q)", ct, rec.Body.String())
	}
	var b struct {
		Error struct{ Code, Message string }
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil {
		t.Fatalf("body %q is not a JSON error: %v", rec.Body.String(), err)
	}
	return b.Error.Code
}

func TestHealthz(t *testing.T) {
	rec := do(t, NewHandler(Options{Verifier: auth.DenyAll}), "GET", "/healthz", "", nil)
	if rec.Code != 200 || rec.Body.String() != "ok" {
		t.Fatalf("got %d %q", rec.Code, rec.Body.String())
	}
}

func TestUnknownRouteIsJSON404(t *testing.T) {
	h := NewHandler(Options{})
	for _, p := range []string{"/", "/nope", "/api"} {
		rec := do(t, h, "GET", p, "", nil)
		if rec.Code != 404 || errorCode(t, rec) != "not_found" {
			t.Errorf("%s: got %d %q", p, rec.Code, rec.Body.String())
		}
	}
	// Under /api/v1 only an authenticated caller can get the 404.
	h = NewHandler(Options{Verifier: okVerifier{}})
	rec := do(t, h, "GET", "/api/v1/nope", "", map[string]string{"Authorization": "Bearer a.b.c"})
	if rec.Code != 404 || errorCode(t, rec) != "not_found" {
		t.Errorf("authenticated unknown route: got %d %q", rec.Code, rec.Body.String())
	}
}

func TestUnknownAPIRouteWithoutTokenIs401(t *testing.T) {
	h := NewHandler(Options{Verifier: okVerifier{}})
	for _, p := range []string{"/api/v1/nope", "/api/v1/", "/api/v1/version/x", "/api/v1"} {
		rec := do(t, h, "GET", p, "", nil)
		if rec.Code != 401 || errorCode(t, rec) != "unauthenticated" {
			t.Errorf("%s: got %d %q", p, rec.Code, rec.Body.String())
		}
	}
}

func TestWrongMethodIsJSON404(t *testing.T) {
	h := NewHandler(Options{Verifier: okVerifier{}})
	rec := do(t, h, "POST", "/api/v1/version", "{}", map[string]string{"Authorization": "Bearer a.b.c"})
	if rec.Code != 404 || errorCode(t, rec) != "not_found" {
		t.Errorf("with token: got %d %q", rec.Code, rec.Body.String())
	}
	rec = do(t, h, "POST", "/api/v1/version", "{}", nil)
	if rec.Code != 401 {
		t.Errorf("without token: got %d", rec.Code)
	}
}

func TestBearerScheme(t *testing.T) {
	h := NewHandler(Options{Verifier: okVerifier{}})
	for auth, want := range map[string]int{
		"Bearer a.b.c": 200, "bearer a.b.c": 200, "BEARER a.b.c": 200,
		"Bearer": 401, "Bearer ": 401, "Bearer  a.b.c": 401, "Basic a.b.c": 401, "a.b.c": 401, "Bearer t": 401, "": 401,
	} {
		rec := do(t, h, "GET", "/api/v1/version", "", map[string]string{"Authorization": auth})
		if rec.Code != want {
			t.Errorf("Authorization %q: got %d, want %d", auth, rec.Code, want)
		}
		if want == 401 && rec.Header().Get("WWW-Authenticate") != "Bearer" {
			t.Errorf("Authorization %q: WWW-Authenticate = %q", auth, rec.Header().Get("WWW-Authenticate"))
		}
	}
}

func TestAPIRoutesRefuseWithoutValidToken(t *testing.T) {
	var logs bytes.Buffer
	h := NewHandler(Options{Verifier: auth.DenyAll, Log: slog.New(slog.NewTextHandler(&logs, nil))})
	for _, r := range Routes() {
		for _, hdr := range []map[string]string{nil, {"Authorization": "Bearer secret-token-value"}, {"Authorization": "Basic abc"}} {
			rec := do(t, h, r.Method, r.Path, "", hdr)
			if rec.Code != 401 || errorCode(t, rec) != "unauthenticated" {
				t.Errorf("%s %s %v: got %d %q", r.Method, r.Path, hdr, rec.Code, rec.Body.String())
			}
		}
	}
	if strings.Contains(logs.String(), "secret-token-value") || strings.Contains(logs.String(), "Bearer") {
		t.Errorf("Authorization header leaked into logs: %s", logs.String())
	}
}

type okVerifier struct{}

func (okVerifier) Verify(_ context.Context, _ string) (auth.Identity, error) {
	return auth.Identity{Subject: "s"}, nil
}

func TestVersionWithValidToken(t *testing.T) {
	h := NewHandler(Options{Verifier: okVerifier{}, Version: "v9"})
	rec := do(t, h, "GET", "/api/v1/version", "", map[string]string{"Authorization": "Bearer a.b.c"})
	if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != `{"version":"v9"}` {
		t.Fatalf("got %d %q", rec.Code, rec.Body.String())
	}
	rec = do(t, h, "GET", "/api/v1/openapi.yaml", "", map[string]string{"Authorization": "Bearer a.b.c"})
	if rec.Code != 200 || !strings.HasPrefix(rec.Body.String(), "openapi: 3.1") {
		t.Fatalf("openapi: got %d", rec.Code)
	}
}

func TestBodyLimit(t *testing.T) {
	h := NewHandler(Options{Verifier: okVerifier{}})
	rec := do(t, h, "POST", "/api/v1/version", strings.Repeat("x", 65<<10), map[string]string{"Authorization": "Bearer a.b.c"})
	if rec.Code != 400 || errorCode(t, rec) != "invalid_request" {
		t.Fatalf("got %d %q", rec.Code, rec.Body.String())
	}
}

func TestHeaders(t *testing.T) {
	h := NewHandler(Options{Verifier: okVerifier{}})
	for name, hdr := range map[string]map[string]string{"authenticated": {"Authorization": "Bearer a.b.c"}, "refused": nil} {
		rec := do(t, h, "GET", "/api/v1/version", "", hdr)
		if rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: headers = %v", name, rec.Header())
		}
	}
}

func TestRoutes_allHaveAnAction(t *testing.T) {
	if len(Routes()) == 0 {
		t.Fatal("no route")
	}
	for _, r := range Routes() {
		if !strings.HasPrefix(r.Path, "/api/v1/") {
			t.Errorf("%s %s is outside /api/v1", r.Method, r.Path)
		}
		if r.Action == 0 {
			t.Errorf("%s %s has no auth.Action", r.Method, r.Path)
		}
		checkTenantSource(t, r)
	}
}

// checkTenantSource: a path with {tenant} declares TenantPath, and only it does.
func checkTenantSource(t *testing.T, r Route) {
	t.Helper()
	has := strings.Contains(r.Path, "{tenant}")
	if has && r.Tenant != TenantPath {
		t.Errorf("%s %s has {tenant} but does not declare TenantPath", r.Method, r.Path)
	}
	if !has && r.Tenant == TenantPath {
		t.Errorf("%s %s declares TenantPath without {tenant}", r.Method, r.Path)
	}
}

func TestRoutes_tenantSourceIsDeclared(t *testing.T) {
	checkTenantSource(t, Route{"GET", "/api/v1/x", auth.TenantRead, TenantNone})
	checkTenantSource(t, Route{"GET", "/api/v1/tenants/{tenant}/x", auth.TenantRead, TenantPath})
	checkTenantSource(t, Route{"GET", "/api/v1/audit", auth.AuditRead, TenantQuery})
	// The checker itself must fail on a wrong declaration.
}
