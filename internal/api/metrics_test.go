// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package api

import (
	"errors"
	"math"
	"net/url"
	"slices"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/api/resource"

	"jazo.ai/platform/api/v1alpha1"

	"jazo.ai/platform/internal/audit"
	"jazo.ai/platform/internal/promql"
)

// answers builds an Answer func from a table keyed by the PromQL query.
func answers(m map[string]float64) func(string) []promql.Sample {
	return func(q string) []promql.Sample {
		if v, ok := m[q]; ok {
			return []promql.Sample{{Labels: map[string]string{}, Value: v}}
		}
		return nil
	}
}

var tenantMetricKeys = []string{"costPerHour", "currency", "gpuAllocated", "gpuQuota", "tokenQuota", "tokensPerHour", "tokensUsed"}

func TestMetrics_noSeriesIsZero(t *testing.T) {
	e := newEnv(t)
	rec := e.call(t, "adminA", "GET", "/api/v1/tenants/a/metrics", "")
	wantStatus(t, rec, 200, "")
	m := decode(t, rec)
	keys := []string{}
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	if !slices.Equal(keys, tenantMetricKeys) {
		t.Fatalf("keys %v", keys)
	}
	for _, k := range []string{"costPerHour", "gpuAllocated", "tokensPerHour", "tokensUsed"} {
		if m[k] != float64(0) {
			t.Errorf("%s = %v, want 0", k, m[k])
		}
	}
	for _, k := range []string{"gpuQuota", "tokenQuota"} {
		if v, present := m[k]; !present || v != nil {
			t.Errorf("%s = %v (present %t), want null", k, v, present)
		}
	}
	if m["currency"] != "EUR" {
		t.Errorf("currency = %v", m["currency"])
	}
}

func TestMetrics_values(t *testing.T) {
	e := newEnv(t)
	e.prom.Answer = answers(map[string]float64{
		`max by (tenant) (jazo:cost_per_hour:tenant{tenant="a"})`: 1.25,
		`max by (tenant) (jazo:gpu_allocated:tenant{tenant="a"})`: 0.5,
		`max by (tenant) (jazo:tokens:tenant:rate1h{tenant="a"})`: 2, // per second
		`max by (tenant) (jazo_tenant_tokens_used{tenant="a"})`:   1234,
	})
	e.fake.AddTenant(withQuotas(tenantObj("a", "Équipe A", "a/m1"), "2", 1000000))
	rec := e.call(t, "viewerA", "GET", "/api/v1/tenants/a/metrics", "")
	wantStatus(t, rec, 200, "")
	m := decode(t, rec)
	want := map[string]any{"costPerHour": 1.25, "gpuAllocated": 0.5, "tokensPerHour": float64(7200), "tokensUsed": float64(1234), "tokenQuota": float64(1e6), "gpuQuota": float64(2), "currency": "EUR"}
	for k, v := range want {
		if m[k] != v {
			t.Errorf("%s = %v, want %v", k, m[k], v)
		}
	}
	// NaN and infinite samples are absent, never encoded.
	e.fake.AddTenant(tenantObj("a", "Équipe A", "a/m1"))
	e.prom.Answer = answers(map[string]float64{
		`max by (tenant) (jazo:cost_per_hour:tenant{tenant="a"})`: math.NaN(),
		`max by (tenant) (jazo_tenant_tokens_used{tenant="a"})`:   math.Inf(-1),
		`max by (tenant) (jazo:tokens:tenant:rate1h{tenant="a"})`: math.Inf(1),
	})
	rec = e.call(t, "adminA", "GET", "/api/v1/tenants/a/metrics", "")
	wantStatus(t, rec, 200, "")
	m = decode(t, rec)
	if m["costPerHour"] != float64(0) || m["gpuQuota"] != nil || m["tokenQuota"] != nil || m["tokensPerHour"] != float64(0) || m["tokensUsed"] != float64(0) {
		t.Errorf("NaN or Inf encoded: %v", m)
	}
}

func TestMetrics_scope(t *testing.T) {
	e := newEnv(t)
	notFound := notFoundBytes()
	for _, tc := range []struct{ caller, path string }{
		{"adminA", "/api/v1/tenants/b/metrics"},
		{"adminA", "/api/v1/tenants/nobody/metrics"},
		{"adminGhost", "/api/v1/tenants/ghost/metrics"},
		{"platformAdmin", "/api/v1/tenants/ghost/metrics"},
		{"platformAdmin", "/api/v1/tenants/_platform/metrics"},
		{"platformAdmin", "/api/v1/tenants/" + url.PathEscape(`a"} or {tenant=~".+`) + "/metrics"},
	} {
		rec := e.call(t, tc.caller, "GET", tc.path, "")
		if rec.Code != 404 || flat(rec) != notFound {
			t.Errorf("%s %s: %s", tc.caller, tc.path, flat(rec))
		}
	}
	wantStatus(t, e.call(t, "roleless", "GET", "/api/v1/tenants/a/metrics", ""), 403, "forbidden")
	if q := e.prom.Queries(); len(q) != 0 {
		t.Fatalf("a refused request reached Prometheus: %v", q)
	}
	wantStatus(t, e.call(t, "platformAdmin", "GET", "/api/v1/tenants/b/metrics", ""), 200, "")
	wantQueries := []string{
		`max by (tenant) (jazo:cost_per_hour:tenant{tenant="b"})`,
		`max by (tenant) (jazo:gpu_allocated:tenant{tenant="b"})`,
		`max by (tenant) (jazo:tokens:tenant:rate1h{tenant="b"})`,
		`max by (tenant) (jazo_tenant_tokens_used{tenant="b"})`,
	}
	got := e.prom.Queries()
	slices.Sort(got)
	slices.Sort(wantQueries)
	if !slices.Equal(got, wantQueries) {
		t.Errorf("queries %q, want exactly %q", got, wantQueries)
	}
}

func TestMetrics_backendDown(t *testing.T) {
	e := newEnv(t)
	e.prom.Err = &promql.StatusError{Status: 503, Body: "down"}
	for _, tc := range []struct{ caller, path string }{
		{"adminA", "/api/v1/tenants/a/metrics"},
		{"platformAdmin", "/api/v1/metrics/overview"},
	} {
		rec := e.call(t, tc.caller, "GET", tc.path, "")
		wantStatus(t, rec, 503, "backend_unavailable")
		if strings.Contains(rec.Body.String(), "down") {
			t.Errorf("detail in the body: %s", rec.Body.String())
		}
	}
	e.prom.Err = &url.Error{Op: "Get", URL: "http://prom.invalid/api/v1/query?query=x", Err: errors.New("connection refused")}
	wantStatus(t, e.call(t, "adminA", "GET", "/api/v1/tenants/a/metrics", ""), 503, "backend_unavailable")
	if strings.Contains(e.logs.String(), "api/v1/query") {
		t.Errorf("query in the log: %s", e.logs.String())
	}
	e.prom.Err = &promql.StatusError{Status: 400, Body: "bad query"}
	wantStatus(t, e.call(t, "adminA", "GET", "/api/v1/tenants/a/metrics", ""), 500, "internal")
}

func TestMetrics_overview(t *testing.T) {
	e := newEnv(t)
	for _, c := range []string{"adminA", "viewerA", "roleless"} {
		wantStatus(t, e.call(t, c, "GET", "/api/v1/metrics/overview", ""), 403, "forbidden")
	}
	if len(e.prom.Queries()) != 0 {
		t.Fatal("a refused request reached Prometheus")
	}
	e.prom.Answer = func(q string) []promql.Sample {
		switch q {
		case `sum(jazo:cost_per_hour:tenant)`:
			return []promql.Sample{{Labels: map[string]string{}, Value: 10}}
		case `sum(jazo:gpu_allocated:tenant)`:
			return []promql.Sample{{Labels: map[string]string{}, Value: 4}}
		case `sum(jazo:tokens:tenant:rate1h)`:
			return []promql.Sample{{Labels: map[string]string{}, Value: 1}}
		case `sum(jazo:cost_per_hour:tenant{tenant="_non_attribue"})`:
			return []promql.Sample{{Labels: map[string]string{}, Value: 2.5}}
		case `sum(jazo:gpu_allocated:tenant{tenant="_non_attribue"})`:
			return []promql.Sample{{Labels: map[string]string{}, Value: 1}}
		case `sum by (phase) (max by (namespace, name, phase) (jazo_modeldeployment_phase))`:
			return []promql.Sample{{Labels: map[string]string{"phase": "Ready"}, Value: 3}, {Labels: map[string]string{"phase": "Pending"}, Value: 1}, {Labels: map[string]string{"phase": "Bad"}, Value: math.NaN()}}
		}
		t.Errorf("unexpected query %q", q)
		return nil
	}
	rec := e.call(t, "platformAdmin", "GET", "/api/v1/metrics/overview", "")
	wantStatus(t, rec, 200, "")
	m := decode(t, rec)
	for k, v := range map[string]any{"costPerHour": float64(10), "gpuAllocated": float64(4), "tokensPerHour": float64(3600), "unattributedCostPerHour": 2.5, "unattributedGpu": float64(1), "currency": "EUR"} {
		if m[k] != v {
			t.Errorf("%s = %v, want %v", k, m[k], v)
		}
	}
	ph := m["modelsByPhase"].(map[string]any)
	if len(ph) != 2 || ph["Ready"] != float64(3) || ph["Pending"] != float64(1) {
		t.Errorf("modelsByPhase = %v", ph)
	}
	// No series at all: zeros and an empty map, not an error.
	e.prom.Answer = nil
	rec = e.call(t, "platformAdmin", "GET", "/api/v1/metrics/overview", "")
	wantStatus(t, rec, 200, "")
	m = decode(t, rec)
	if m["costPerHour"] != float64(0) || len(m["modelsByPhase"].(map[string]any)) != 0 {
		t.Errorf("empty: %v", m)
	}
}

func TestMetrics_neverTouchesTheJournal(t *testing.T) {
	e := newEnv(t)
	e.call(t, "adminA", "GET", "/api/v1/tenants/a/metrics", "")
	e.call(t, "platformAdmin", "GET", "/api/v1/metrics/overview", "")
	if e.journal.Calls() != 0 {
		t.Error("journal reached")
	}
	_ = audit.PlatformTenant
}

func withQuotas(t *v1alpha1.Tenant, gpu string, tokens int64) *v1alpha1.Tenant {
	t.Spec.GPUQuota = resource.MustParse(gpu)
	t.Spec.TokenQuotaPerMonth = tokens
	return t
}

// A quota that exists is read from the Tenant object, never shown as null
// because Prometheus has not scraped the gauge yet; usage stays zero without
// a series.
func TestMetrics_quotaWithoutSeries(t *testing.T) {
	e := newEnv(t)
	e.fake.AddTenant(withQuotas(tenantObj("a", "Équipe A", "a/m1"), "1500m", 5000))
	rec := e.call(t, "adminA", "GET", "/api/v1/tenants/a/metrics", "")
	wantStatus(t, rec, 200, "")
	m := decode(t, rec)
	if m["gpuQuota"] != 1.5 || m["tokenQuota"] != float64(5000) || m["tokensUsed"] != float64(0) {
		t.Errorf("metrics = %v", m)
	}
	for _, q := range e.prom.Queries() {
		if strings.Contains(q, "quota") {
			t.Errorf("quota read from Prometheus: %s", q)
		}
	}
}

func TestMetrics_currencyIsConfigured(t *testing.T) {
	e := newEnv(t)
	h := NewHandler(Options{Verifier: e.v, Product: e.fake, Audit: e.journal, Metrics: e.prom, Catalog: e.cat, Currency: "CHF"})
	for _, p := range []string{"/api/v1/tenants/a/metrics", "/api/v1/metrics/overview"} {
		rec := do(t, h, "GET", p, "", map[string]string{"Authorization": "Bearer " + e.tok["platformAdmin"]})
		wantStatus(t, rec, 200, "")
		if got := decode(t, rec)["currency"]; got != "CHF" {
			t.Errorf("%s: currency = %v, want CHF", p, got)
		}
	}
}
