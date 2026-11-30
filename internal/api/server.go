// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// Package api is the HTTP layer of jazo-api (removable API/console part, ADR 0011): a
// stateless REST API in front of the Kubernetes API, Loki and Prometheus.
package api

import (
	"context"
	_ "embed"
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	"jazo.ai/platform/internal/api/auth"
	"jazo.ai/platform/internal/audit"
	"jazo.ai/platform/internal/catalog"
	"jazo.ai/platform/internal/config"
	"jazo.ai/platform/internal/promql"
)

// maxBodyBytes is the largest request body accepted.
const maxBodyBytes = 64 << 10

// openapiSpec is the contract served at GET /api/v1/openapi.yaml.
//
//go:embed openapi.yaml
var openapiSpec []byte

// AuditAPI is the backend of the audit routes: the reads of the journal the
// handlers make (*audit.Client satisfies it; the tests use apitest.FakeAudit).
// The writes of the journal (erasure) are the CLI's, never the API's.
type AuditAPI interface {
	Query(ctx context.Context, f audit.Filter) ([]audit.Entry, error)
	Erasures(ctx context.Context) ([]audit.Erasure, error)
}

// MetricsAPI is the backend of the metrics routes: an instant query of
// Prometheus (*promql.Client satisfies it; the tests use apitest.FakeMetrics).
type MetricsAPI interface {
	Vector(ctx context.Context, query string) ([]promql.Sample, error)
}

// Options are the dependencies of the handler.
type Options struct {
	Verifier auth.Verifier
	Product  ProductAPI
	Audit    AuditAPI
	Metrics  MetricsAPI
	Catalog  catalog.Catalog
	Version  string
	// Currency is the ISO 4217 code of the amounts of the metrics routes
	// (cost.currency); empty means config.DefaultCostCurrency.
	Currency string
	Log      *slog.Logger
	// KeyWait bounds the wait for the Secret of a key being created; zero
	// means DefaultKeyWait.
	KeyWait time.Duration
	// UI serves every path outside /api/v1 and /healthz (the console,
	// internal/api/ui); nil keeps the JSON 404 of J3b there.
	UI http.Handler
}

// TenantSource says where the tenant of a request comes from, for the
// authorization of its route.
type TenantSource int

const (
	// TenantNone means the route names no tenant.
	TenantNone TenantSource = iota
	// TenantPath means the tenant is the {tenant} segment of the path.
	TenantPath
	// TenantQuery means the tenant is the optional ?tenant= parameter.
	TenantQuery
)

// Route is a route under /api/v1, the action it requires and where its
// tenant comes from. A path containing {tenant} must declare TenantPath, and
// only such a path may (a test checks both).
type Route struct {
	Method, Path string
	Action       auth.Action
	Tenant       TenantSource
}

type route struct {
	Route
	handler func(o Options) http.HandlerFunc
}

var routes = []route{
	{Route{http.MethodGet, "/api/v1/me", auth.Authenticated, TenantNone}, me},
	{Route{http.MethodGet, "/api/v1/version", auth.Authenticated, TenantNone}, func(o Options) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"version": o.Version})
		}
	}},
	{Route{http.MethodGet, "/api/v1/tenants", auth.TenantRead, TenantNone}, listTenants},
	{Route{http.MethodPost, "/api/v1/tenants", auth.TenantWrite, TenantNone}, createTenant},
	{Route{http.MethodGet, "/api/v1/tenants/{tenant}", auth.TenantRead, TenantPath}, getTenant},
	{Route{http.MethodPatch, "/api/v1/tenants/{tenant}", auth.TenantWrite, TenantPath}, patchTenant},
	{Route{http.MethodDelete, "/api/v1/tenants/{tenant}", auth.TenantWrite, TenantPath}, deleteTenant},
	{Route{http.MethodGet, "/api/v1/catalog", auth.CatalogRead, TenantNone}, getCatalog},
	{Route{http.MethodGet, "/api/v1/models", auth.ModelRead, TenantNone}, listSharedModels},
	{Route{http.MethodPost, "/api/v1/models", auth.ModelWrite, TenantNone}, createSharedModel},
	{Route{http.MethodDelete, "/api/v1/models/{name}", auth.ModelWrite, TenantNone}, deleteSharedModel},
	{Route{http.MethodGet, "/api/v1/tenants/{tenant}/models", auth.ModelRead, TenantPath}, listTenantModels},
	{Route{http.MethodPost, "/api/v1/tenants/{tenant}/models", auth.ModelWrite, TenantPath}, createTenantModel},
	{Route{http.MethodDelete, "/api/v1/tenants/{tenant}/models/{name}", auth.ModelWrite, TenantPath}, deleteTenantModel},
	{Route{http.MethodGet, "/api/v1/tenants/{tenant}/keys", auth.KeyRead, TenantPath}, listKeys},
	{Route{http.MethodPost, "/api/v1/tenants/{tenant}/keys", auth.KeyWrite, TenantPath}, createKey},
	{Route{http.MethodDelete, "/api/v1/tenants/{tenant}/keys/{key}", auth.KeyWrite, TenantPath}, deleteKey},
	{Route{http.MethodGet, "/api/v1/audit", auth.AuditRead, TenantQuery}, getAudit},
	{Route{http.MethodGet, "/api/v1/audit/erasures", auth.ErasureRead, TenantNone}, listErasures},
	{Route{http.MethodGet, "/api/v1/tenants/{tenant}/metrics", auth.TenantMetricsRead, TenantPath}, getTenantMetrics},
	{Route{http.MethodGet, "/api/v1/metrics/overview", auth.PlatformMetricsRead, TenantNone}, getMetricsOverview},
	{Route{http.MethodGet, "/api/v1/openapi.yaml", auth.Authenticated, TenantNone}, func(Options) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/yaml")
			_, _ = w.Write(openapiSpec)
		}
	}},
}

// Routes lists the routes under /api/v1 (GET /healthz is outside the API).
func Routes() []Route {
	out := make([]Route, len(routes))
	for i, r := range routes {
		out[i] = r.Route
	}
	return out
}

// NewHandler builds the handler of jazo-api. Every route of /api/v1 needs a
// token accepted by o.Verifier; GET /healthz and unknown paths do not.
func NewHandler(o Options) http.Handler { return newHandler(o, routes) }

func newHandler(o Options, routes []route) http.Handler {
	if o.Verifier == nil {
		o.Verifier = auth.DenyAll
	}
	if o.Log == nil {
		o.Log = slog.Default()
	}
	if o.Currency == "" {
		o.Currency = config.DefaultCostCurrency
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("ok"))
	})
	for _, r := range routes {
		mux.Handle(r.Method+" "+r.Path, authorized(r.Route, r.handler(o)))
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { writeNotFound(w) })
	// Deny by default: everything under /api/v1, existing or not, needs a
	// token first, so an anonymous caller cannot tell a real path from a
	// missing one. Other paths (and /healthz) are public.
	root := http.NewServeMux()
	root.Handle("/api/v1", authenticated(o, mux))
	root.Handle("/api/v1/", authenticated(o, mux))
	root.Handle("/healthz", mux)
	if o.UI != nil {
		root.Handle("/", o.UI)
	} else {
		root.Handle("/", mux)
	}
	return limits(root)
}

// limits sets the response headers of every answer and caps request bodies.
func limits(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if r.ContentLength > maxBodyBytes {
			WriteError(w, http.StatusBadRequest, CodeInvalidRequest, "Corps de requête trop volumineux (64 Kio au plus).")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
		next.ServeHTTP(w, r)
	})
}
