// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"jazo.ai/platform/api/v1alpha1"
	"jazo.ai/platform/internal/api/apitest"
	"jazo.ai/platform/internal/api/auth"
	"jazo.ai/platform/internal/api/auth/authtest"
	"jazo.ai/platform/internal/catalog"
)

const (
	jsonCT       = "application/json"
	smallModel   = "qwen2.5-0.5b-instruct"
	vllmModel    = "qwen2.5-7b-instruct-awq"
	gatedModel   = "llama-3.1-8b-instruct"
	canary       = "CANARY-7f3a9c-internal-detail"
	committedCat = "../../platform-core/models/catalog.yaml"
)

// env is the real handler chain (real token verification on a test issuer)
// over a fake backend, with the five testCallers of the route tests.
type env struct {
	v    auth.Verifier
	cat  catalog.Catalog
	h    http.Handler
	fake *apitest.FakeProduct
	// journal and prom are the fake Loki and Prometheus behind the handler.
	journal *apitest.FakeAudit
	prom    *apitest.FakeMetrics
	logs    *bytes.Buffer
	tok     map[string]string
}

// The testCallers. adminGhost administers a tenant whose Keycloak group exists
// but whose Tenant object does not.
var testCallers = map[string][]string{
	"platformAdmin": {authtest.PlatformAdminGroup},
	"adminA":        {authtest.AdminGroup("a")},
	"viewerA":       {authtest.ViewerGroup("a")},
	"adminB":        {authtest.AdminGroup("b")},
	"roleless":      nil,
	"adminGhost":    {authtest.AdminGroup("ghost")},
	"adminDefault":  {authtest.AdminGroup("default")},
}

func tenantObj(name, display string, models ...string) *v1alpha1.Tenant {
	return &v1alpha1.Tenant{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: v1alpha1.TenantSpec{DisplayName: display, AllowedModels: models},
		Status: v1alpha1.TenantStatus{Conditions: []metav1.Condition{{Type: v1alpha1.ConditionReady, Status: metav1.ConditionTrue}}}}
}

// notReady is a tenant the operator has not made ready yet.
func notReady(t *v1alpha1.Tenant) *v1alpha1.Tenant {
	t.Status.Conditions = nil
	return t
}

func modelObj(ns, name, model string) *v1alpha1.ModelDeployment {
	return &v1alpha1.ModelDeployment{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name}, Spec: v1alpha1.ModelDeploymentSpec{Model: model,
		Autoscaling: v1alpha1.Autoscaling{MinReplicas: 1, MaxReplicas: 1, QueueTarget: 4}}}
}

func newEnv(t *testing.T) *env {
	t.Helper()
	iss := authtest.New(t)
	v, err := auth.NewOIDCVerifier(context.Background(), iss.URL(), iss.JWKSURL(), "jazo-api", "jazo-console")
	if err != nil {
		t.Fatal(err)
	}
	cat, err := catalog.LoadFile(committedCat)
	if err != nil {
		t.Fatal(err)
	}
	e := &env{v: v, cat: cat, tok: map[string]string{}}
	e.reset()
	for name, groups := range testCallers {
		opts := []authtest.Option{authtest.Subject(name)}
		if groups != nil {
			opts = append(opts, authtest.Groups(groups...))
		}
		e.tok[name] = iss.Token(opts...)
	}
	return e
}

// reset gives the env a fresh backend (seeded) and fresh logs, keeping the
// issuer and the tokens: a test that needs a clean state per case calls it
// instead of paying for a new issuer.
func (e *env) reset() *env {
	e.fake = apitest.NewFake().
		AddTenant(tenantObj("a", "Équipe A", "a/m1")).
		AddTenant(tenantObj("b", "Équipe B", "b/m2")).
		AddTenant(tenantObj("chat", "Chat")).
		AddTenant(tenantObj("default", "Défaut", smallModel)).
		AddModel(modelObj("jazo-models", "shared-one", smallModel)).
		AddModel(modelObj("tenant-a", "m1", smallModel)).
		AddModel(modelObj("tenant-b", "m2", smallModel))
	e.journal, e.prom = &apitest.FakeAudit{}, &apitest.FakeMetrics{}
	e.logs = &bytes.Buffer{}
	e.h = NewHandler(Options{Verifier: e.v, Product: e.fake, Audit: e.journal, Metrics: e.prom, Catalog: e.cat, Version: "v", Log: slog.New(slog.NewTextHandler(e.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))})
	return e
}

// call sends a request as caller; a non-empty body is sent as JSON.
func (e *env) call(t *testing.T, caller, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	hdr := map[string]string{}
	if tok, ok := e.tok[caller]; ok {
		hdr["Authorization"] = "Bearer " + tok
	}
	if body != "" {
		hdr["Content-Type"] = jsonCT
	}
	return do(t, e.h, method, path, body, hdr)
}

// callCT is call with an explicit Content-Type.
func (e *env) callCT(t *testing.T, caller, method, path, body, ct string) *httptest.ResponseRecorder {
	t.Helper()
	hdr := map[string]string{"Authorization": "Bearer " + e.tok[caller]}
	if ct != "" {
		hdr["Content-Type"] = ct
	}
	return do(t, e.h, method, path, body, hdr)
}

func decode(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("body %q: %v", rec.Body.String(), err)
	}
	return m
}

func wantStatus(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status %d, want %d: %s", rec.Code, status, rec.Body.String())
	}
	if code != "" {
		if got := errorCode(t, rec); got != code {
			t.Fatalf("error code %q, want %q: %s", got, code, rec.Body.String())
		}
	}
}

func names(t *testing.T, m map[string]any, key string) []string {
	t.Helper()
	list, ok := m[key].([]any)
	if !ok {
		t.Fatalf("%s is not a list: %v", key, m[key])
	}
	out := []string{}
	for _, it := range list {
		out = append(out, it.(map[string]any)["name"].(string))
	}
	return out
}

func flat(rec *httptest.ResponseRecorder) string {
	return fmt.Sprintf("%d %v %q", rec.Code, rec.Header(), rec.Body.String())
}

// notFoundBytes is what writeNotFound writes behind the headers of the server.
func notFoundBytes() string {
	rec := httptest.NewRecorder()
	rec.Header().Set("Cache-Control", "no-store")
	rec.Header().Set("X-Content-Type-Options", "nosniff")
	writeNotFound(rec)
	return flat(rec)
}

// Every route of the tenant, catalogue and model families, with a body that
// would pass validation, for the tables below.
type resRoute struct{ method, path, body string }

var tenantRoutes = []resRoute{
	{"GET", "/api/v1/tenants/a", ""},
	{"PATCH", "/api/v1/tenants/a", `{"displayName":"X"}`},
	{"DELETE", "/api/v1/tenants/a", `{"confirm":"a"}`},
	{"GET", "/api/v1/tenants/a/models", ""},
	{"POST", "/api/v1/tenants/a/models", `{"model":"` + smallModel + `","name":"new"}`},
	{"DELETE", "/api/v1/tenants/a/models/m1", ""},
}

var platformRoutes = []resRoute{
	{"POST", "/api/v1/tenants", `{"name":"new"}`},
	{"POST", "/api/v1/models", `{"model":"` + smallModel + `","name":"new"}`},
	{"DELETE", "/api/v1/models/shared-one", ""},
}

func isWrite(r resRoute) bool { return r.method != "GET" }

func swapTenant(r resRoute, tenant string) resRoute {
	r.path = strings.Replace(r.path, "/tenants/a", "/tenants/"+tenant, 1)
	return r
}
