// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"jazo.ai/platform/internal/api/auth"
	"jazo.ai/platform/internal/api/auth/authtest"
)

func realHandler(t *testing.T, logs *bytes.Buffer) (http.Handler, *authtest.Issuer) {
	t.Helper()
	iss := authtest.New(t)
	v, err := auth.NewOIDCVerifier(context.Background(), iss.URL(), iss.JWKSURL(), "jazo-api", "jazo-console")
	if err != nil {
		t.Fatal(err)
	}
	var log *slog.Logger
	if logs != nil {
		log = slog.New(slog.NewTextHandler(logs, nil))
	}
	return NewHandler(Options{Verifier: v, Version: "v1", Log: log}), iss
}

func bearer(tok string) map[string]string { return map[string]string{"Authorization": "Bearer " + tok} }

func TestMiddleware_401IsJSON(t *testing.T) {
	var logs bytes.Buffer
	h, iss := realHandler(t, &logs)
	secret := iss.Token(authtest.Type("ID"), authtest.Groups("/secret-group-name"))
	for name, hdr := range map[string]map[string]string{
		"no header":       nil,
		"basic":           {"Authorization": "Basic abc"},
		"garbage":         bearer("garbage"),
		"ID token":        bearer(secret),
		"other azp":       bearer(iss.Token(authtest.AuthorizedParty("grafana"))),
		"expired":         bearer(iss.Token(authtest.Claim("exp", 1))),
		"alg none":        bearer(iss.Token(authtest.AlgNone())),
		"groups not list": bearer(iss.Token(authtest.Claim("groups", "x"))),
	} {
		for _, p := range []string{"/api/v1/me", "/api/v1/version", "/api/v1/nope"} {
			rec := do(t, h, "GET", p, "", hdr)
			if rec.Code != 401 || errorCode(t, rec) != "unauthenticated" {
				t.Errorf("%s %s: got %d %q", name, p, rec.Code, rec.Body.String())
			}
			if rec.Header().Get("WWW-Authenticate") != "Bearer" {
				t.Errorf("%s %s: WWW-Authenticate = %q", name, p, rec.Header().Get("WWW-Authenticate"))
			}
			if rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
				t.Errorf("%s %s: missing security headers", name, p)
			}
			if strings.Contains(rec.Body.String(), "jazo-api") || strings.Contains(rec.Body.String(), "azp") {
				t.Errorf("%s %s: the body explains the refusal: %q", name, p, rec.Body.String())
			}
		}
	}
	for _, leak := range []string{secret, "secret-group-name", "Bearer ", "Authorization", "garbage"} {
		if strings.Contains(logs.String(), leak) {
			t.Errorf("logs contain %q:\n%s", leak, logs.String())
		}
	}
	if !strings.Contains(logs.String(), "level=WARN") {
		t.Errorf("refusals are not logged at warn level:\n%s", logs.String())
	}
}

func TestMiddleware_keysUnreachableIs401(t *testing.T) {
	h, iss := realHandler(t, nil)
	iss.Unavailable(true)
	rec := do(t, h, "GET", "/api/v1/me", "", bearer(iss.Token()))
	if rec.Code != 401 || errorCode(t, rec) != "unauthenticated" {
		t.Errorf("got %d %q", rec.Code, rec.Body.String())
	}
}

type meBody struct {
	Subject       string `json:"subject"`
	Username      string `json:"username"`
	PlatformAdmin bool   `json:"platformAdmin"`
	Tenants       []struct{ Name, Role string }
}

func TestMe(t *testing.T) {
	h, iss := realHandler(t, nil)
	tests := []struct {
		name     string
		opts     []authtest.Option
		platform bool
		tenants  []struct{ Name, Role string }
	}{
		{"no groups", nil, false, nil},
		{"platform admin", []authtest.Option{authtest.Groups(authtest.PlatformAdminGroup)}, true, nil},
		{"platform admin and tenants", []authtest.Option{authtest.Groups(authtest.ViewerGroup("b"), authtest.PlatformAdminGroup, authtest.AdminGroup("a"))}, true,
			[]struct{ Name, Role string }{{"a", "tenant-admin"}, {"b", "viewer"}}},
		{"admin and viewer of the same tenant", []authtest.Option{authtest.Groups(authtest.ViewerGroup("a"), authtest.AdminGroup("a"))}, false,
			[]struct{ Name, Role string }{{"a", "tenant-admin"}}},
		{"unrelated groups", []authtest.Option{authtest.Groups("/tenants/a", "/x/platform-admins")}, false, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := do(t, h, "GET", "/api/v1/me", "", bearer(iss.Token(append([]authtest.Option{authtest.Subject("u-9"), authtest.Username("zoe")}, tt.opts...)...)))
			if rec.Code != 200 || rec.Header().Get("Content-Type") != "application/json" {
				t.Fatalf("got %d %q (%s)", rec.Code, rec.Body.String(), rec.Header().Get("Content-Type"))
			}
			if !strings.Contains(rec.Body.String(), `"tenants":[`) {
				t.Errorf("tenants must be a list, never null: %s", rec.Body.String())
			}
			var b meBody
			if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil {
				t.Fatal(err)
			}
			if b.Subject != "u-9" || b.Username != "zoe" || b.PlatformAdmin != tt.platform || len(b.Tenants) != len(tt.tenants) {
				t.Fatalf("body = %s", rec.Body.String())
			}
			for i, want := range tt.tenants {
				if b.Tenants[i] != want {
					t.Errorf("tenants[%d] = %+v, want %+v", i, b.Tenants[i], want)
				}
			}
		})
	}
}

// callers of the authorization tests, by name.
var callers = map[string][]authtest.Option{
	"platform":  {authtest.Groups(authtest.PlatformAdminGroup)},
	"adminA":    {authtest.Groups(authtest.AdminGroup("a"))},
	"viewerA":   {authtest.Groups(authtest.ViewerGroup("a"))},
	"adminB":    {authtest.Groups(authtest.AdminGroup("b"))},
	"roleless":  nil,
	"unrelated": {authtest.Groups("/tenants/a")}, // member of the tenant group: no role
}

// syntheticRoutes covers every kind of route of Tasks 5 to 7; handler counts calls.
func syntheticRoutes(calls *int) []route {
	h := func(Options) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { *calls++; w.WriteHeader(204) }
	}
	return []route{
		{Route{"GET", "/api/v1/open", auth.Authenticated, TenantNone}, h},
		{Route{"GET", "/api/v1/p/{tenant}/viewer", auth.TenantRead, TenantPath}, h},
		{Route{"POST", "/api/v1/p/{tenant}/admin", auth.KeyWrite, TenantPath}, h},
		{Route{"GET", "/api/v1/p/{tenant}/platform", auth.TenantWrite, TenantPath}, h},
		{Route{"GET", "/api/v1/n/viewer", auth.CatalogRead, TenantNone}, h},
		{Route{"GET", "/api/v1/n/admin", auth.AuditRead, TenantNone}, h},
		{Route{"GET", "/api/v1/n/platform", auth.PlatformMetricsRead, TenantNone}, h},
		{Route{"GET", "/api/v1/q/viewer", auth.TenantRead, TenantQuery}, h},
		{Route{"GET", "/api/v1/q/admin", auth.AuditRead, TenantQuery}, h},
		{Route{"GET", "/api/v1/noaction", 0, TenantNone}, h},
	}
}

func TestAuthorization_isDenyByDefault(t *testing.T) {
	iss := authtest.New(t)
	v, _ := auth.NewOIDCVerifier(context.Background(), iss.URL(), iss.JWKSURL(), "jazo-api", "jazo-console")
	calls := 0
	h := newHandler(Options{Verifier: v}, syntheticRoutes(&calls))
	const hostile = `a"} or {tenant=~".+`
	type tc struct{ method, path string }
	// want: status per caller in the order platform, adminA, viewerA, adminB, roleless, unrelated.
	order := []string{"platform", "adminA", "viewerA", "adminB", "roleless", "unrelated"}
	tests := []struct {
		req  tc
		want [6]int
	}{
		{tc{"GET", "/api/v1/open"}, [6]int{204, 204, 204, 204, 204, 204}},
		// path tenant a and b, viewer-level, admin-level and platform-only actions
		{tc{"GET", "/api/v1/p/a/viewer"}, [6]int{204, 204, 204, 404, 403, 403}},
		{tc{"GET", "/api/v1/p/b/viewer"}, [6]int{204, 404, 404, 204, 403, 403}},
		{tc{"POST", "/api/v1/p/a/admin"}, [6]int{204, 204, 403, 404, 403, 403}},
		{tc{"POST", "/api/v1/p/b/admin"}, [6]int{204, 404, 404, 204, 403, 403}},
		{tc{"GET", "/api/v1/p/a/platform"}, [6]int{204, 403, 403, 404, 403, 403}},
		{tc{"GET", "/api/v1/p/b/platform"}, [6]int{204, 404, 404, 403, 403, 403}},
		{tc{"GET", "/api/v1/p/nobody/viewer"}, [6]int{204, 404, 404, 404, 403, 403}},
		{tc{"GET", "/api/v1/p/A%20b/viewer"}, [6]int{204, 404, 404, 404, 403, 403}},
		// no tenant in the request: the entry gate
		{tc{"GET", "/api/v1/n/viewer"}, [6]int{204, 204, 204, 204, 403, 403}},
		{tc{"GET", "/api/v1/n/admin"}, [6]int{204, 204, 403, 204, 403, 403}},
		{tc{"GET", "/api/v1/n/platform"}, [6]int{204, 403, 403, 403, 403, 403}},
		// optional tenant in the query
		{tc{"GET", "/api/v1/q/viewer?tenant=a"}, [6]int{204, 204, 204, 404, 403, 403}},
		{tc{"GET", "/api/v1/q/viewer?tenant=b"}, [6]int{204, 404, 404, 204, 403, 403}},
		{tc{"GET", "/api/v1/q/viewer"}, [6]int{204, 204, 204, 204, 403, 403}},
		{tc{"GET", "/api/v1/q/viewer?tenant="}, [6]int{204, 204, 204, 204, 403, 403}},
		{tc{"GET", "/api/v1/q/viewer?tenant=a&tenant=b"}, [6]int{400, 400, 400, 400, 403, 403}},
		{tc{"GET", "/api/v1/q/viewer?tenant=" + url.QueryEscape(hostile)}, [6]int{204, 404, 404, 404, 403, 403}},
		{tc{"GET", "/api/v1/q/admin?tenant=a"}, [6]int{204, 204, 403, 404, 403, 403}},
		{tc{"GET", "/api/v1/q/admin"}, [6]int{204, 204, 403, 204, 403, 403}},
		// a route without action is refused to everyone
		{tc{"GET", "/api/v1/noaction"}, [6]int{403, 403, 403, 403, 403, 403}},
	}
	for _, tt := range tests {
		for i, caller := range order {
			tok := iss.Token(callers[caller]...)
			before := calls
			rec := do(t, h, tt.req.method, tt.req.path, "", bearer(tok))
			if rec.Code != tt.want[i] {
				t.Errorf("%s %s as %s: got %d, want %d", tt.req.method, tt.req.path, caller, rec.Code, tt.want[i])
			}
			ran := calls - before
			if tt.want[i] == 204 && ran != 1 || tt.want[i] != 204 && ran != 0 {
				t.Errorf("%s %s as %s: handler ran %d times for status %d", tt.req.method, tt.req.path, caller, ran, rec.Code)
			}
			switch tt.want[i] {
			case 403:
				if errorCode(t, rec) != "forbidden" {
					t.Errorf("%s %s as %s: body %q", tt.req.method, tt.req.path, caller, rec.Body.String())
				}
			case 400:
				if errorCode(t, rec) != "invalid_request" {
					t.Errorf("%s %s as %s: body %q", tt.req.method, tt.req.path, caller, rec.Body.String())
				}
			case 404:
				if errorCode(t, rec) != "not_found" {
					t.Errorf("%s %s as %s: body %q", tt.req.method, tt.req.path, caller, rec.Body.String())
				}
			}
		}
	}
}

// TestAuthorization_404IsTheSameAsAnyOther: the 404 of the middleware, the
// one of the unknown-route handler and the one of writeNotFound (which the
// tenant handlers will call) are byte-identical.
func TestAuthorization_404IsTheSameAsAnyOther(t *testing.T) {
	iss := authtest.New(t)
	v, _ := auth.NewOIDCVerifier(context.Background(), iss.URL(), iss.JWKSURL(), "jazo-api", "jazo-console")
	calls := 0
	h := newHandler(Options{Verifier: v}, syntheticRoutes(&calls))
	tok := bearer(iss.Token(callers["adminA"]...))
	flatten := func(rec *httptest.ResponseRecorder) string {
		return fmt.Sprintf("%d %v %q", rec.Code, rec.Header(), rec.Body.String())
	}
	direct := httptest.NewRecorder()
	direct.Header().Set("Cache-Control", "no-store")
	direct.Header().Set("X-Content-Type-Options", "nosniff")
	writeNotFound(direct)
	want := flatten(direct)
	for _, p := range []string{"/api/v1/p/b/viewer", "/api/v1/p/ghost/viewer", "/api/v1/nope", "/api/v1/q/viewer?tenant=b"} {
		if got := flatten(do(t, h, "GET", p, "", tok)); got != want {
			t.Errorf("%s: %s, want %s", p, got, want)
		}
	}
}

func TestRoleless_403EverywhereButMeVersionOpenAPI(t *testing.T) {
	iss := authtest.New(t)
	v, _ := auth.NewOIDCVerifier(context.Background(), iss.URL(), iss.JWKSURL(), "jazo-api", "jazo-console")
	calls := 0
	all := append(append([]route{}, routes...), syntheticRoutes(&calls)...)
	h := newHandler(Options{Verifier: v, Version: "v"}, all)
	tok := bearer(iss.Token())
	forbidden := 0
	for _, r := range all {
		path := strings.ReplaceAll(r.Path, "{tenant}", "a")
		rec := do(t, h, r.Method, path, "", tok)
		allowed := r.Action == auth.Authenticated
		if allowed && rec.Code != 200 && rec.Code != 204 || !allowed && rec.Code != 403 {
			t.Errorf("%s %s (action %v) as role-less: got %d", r.Method, path, r.Action, rec.Code)
		}
		if !allowed {
			forbidden++
		}
	}
	if forbidden < 9 {
		t.Fatalf("only %d refused routes exercised", forbidden)
	}
	for _, p := range []string{"/api/v1/me", "/api/v1/version", "/api/v1/openapi.yaml"} {
		if rec := do(t, h, "GET", p, "", tok); rec.Code != 200 {
			t.Errorf("%s: got %d", p, rec.Code)
		}
	}
}

type countingVerifier struct {
	calls int
	err   error
}

func (c *countingVerifier) Verify(context.Context, string) (auth.Identity, error) {
	c.calls++
	return auth.Identity{Subject: "s"}, c.err
}

func TestMiddleware_onlyCompactJWSReachesTheVerifier(t *testing.T) {
	cv := &countingVerifier{}
	h := NewHandler(Options{Verifier: cv})
	for name, v := range map[string]string{
		"json serialisation": `{"payload":"e30","signatures":[{"protected":"e30","signature":"c2ln"}]}`,
		"nbsp":               "a.b.c\u00a0",
		"nbsp inside":        "a.b\u00a0.c",
		"newline inside":     "a.b\n.c",
		"tab":                "a.b.c\td",
		"too long":           strings.Repeat("a", 17<<10) + ".b.c",
		"two segments":       "a.b",
		"four segments":      "a.b.c.d",
		"empty segment":      "a..c",
		"empty signature":    "a.b.",
		"standard base64":    "a+b.c/d.e=",
	} {
		rec := do(t, h, "GET", "/api/v1/version", "", map[string]string{"Authorization": "Bearer " + v})
		if rec.Code != 401 || errorCode(t, rec) != "unauthenticated" {
			t.Errorf("%s: got %d %q", name, rec.Code, rec.Body.String())
		}
	}
	if cv.calls != 0 {
		t.Errorf("the verifier was called %d times for malformed values", cv.calls)
	}
	if rec := do(t, h, "GET", "/api/v1/version", "", bearer(strings.Repeat("a", 5<<10)+".b-_.c")); rec.Code != 200 || cv.calls != 1 {
		t.Errorf("a well-formed value must reach the verifier: %d, %d calls", rec.Code, cv.calls)
	}
}

func TestMiddleware_logsTruncatedCause(t *testing.T) {
	var logs bytes.Buffer
	cv := &countingVerifier{err: errors.New(strings.Repeat("x", 5000))}
	h := NewHandler(Options{Verifier: cv, Log: slog.New(slog.NewTextHandler(&logs, nil))})
	rec := do(t, h, "GET", "/api/v1/version", "", bearer("a.b.c"))
	if rec.Code != 401 {
		t.Fatalf("got %d", rec.Code)
	}
	if logs.Len() > 1500 || !strings.Contains(logs.String(), "truncated") {
		t.Errorf("cause not truncated (%d bytes): %.200s", logs.Len(), logs.String())
	}
}
