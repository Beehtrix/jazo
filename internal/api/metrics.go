// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package api

import (
	"context"
	"math"
	"net/http"
	"strconv"
	"sync"
	"time"

	"jazo.ai/platform/internal/product"
	"jazo.ai/platform/internal/promql"
)

// metricsBudget bounds all the queries of one request (the route allows 45 s).
const metricsBudget = 20 * time.Second

// maxPhases bounds the phases of the overview.
const maxPhases = 64

// The series read. Names are those of the recording rules
// (platform-core/components/monitoring/configs/rules-cost.yaml: label tenant)
// and of the operator gauges (internal/operator/metrics: labels tenant,
// namespace, name, phase). Tenant metrics are always read through
// tenantQuery: the tenant is the only caller value that reaches PromQL, once
// validated, as a quoted label matcher.
const (
	metricCostPerHour  = "jazo:cost_per_hour:tenant"
	metricGPUAllocated = "jazo:gpu_allocated:tenant"
	metricTokensRate   = "jazo:tokens:tenant:rate1h" // tokens per second over 1 h
	metricTokensUsed   = "jazo_tenant_tokens_used"

	// unattributed is the tenant label of the GPUs of shared models without
	// traffic in the last hour.
	unattributed = "_non_attribue"

	queryTotalCost        = "sum(" + metricCostPerHour + ")"
	queryTotalGPU         = "sum(" + metricGPUAllocated + ")"
	queryTotalTokens      = "sum(" + metricTokensRate + ")"
	queryUnattributedCost = "sum(" + metricCostPerHour + `{tenant="` + unattributed + `"})`
	queryUnattributedGPU  = "sum(" + metricGPUAllocated + `{tenant="` + unattributed + `"})`
	queryByPhase          = "sum by (phase) (max by (namespace, name, phase) (jazo_modeldeployment_phase))"
)

// tenantQuery is the instant query of metric for tenant: max by (tenant)
// because the operator gauges are scraped from every operator pod, so that a
// rollout does not double a series. The tenant name is checked again here and
// placed in the matcher quoted, whatever the caller.
func tenantQuery(metric, tenant string) (string, error) {
	if err := product.ValidTenantName(tenant); err != nil {
		return "", err
	}
	return "max by (tenant) (" + metric + "{tenant=" + strconv.Quote(tenant) + "})", nil
}

// vectors runs the queries concurrently, in one budget, and returns their
// answers in order; the first failure (in order) is returned.
func vectors(ctx context.Context, m MetricsAPI, queries ...string) ([][]promql.Sample, error) {
	ctx, cancel := context.WithTimeout(ctx, metricsBudget)
	defer cancel()
	out := make([][]promql.Sample, len(queries))
	errs := make([]error, len(queries))
	var wg sync.WaitGroup
	for i, q := range queries {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out[i], errs[i] = m.Vector(ctx, q)
		}()
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// finite returns the value of the first sample that is a number: NaN and
// infinite samples are absent, never encoded.
func finite(samples []promql.Sample) (float64, bool) {
	for _, s := range samples {
		if !math.IsNaN(s.Value) && !math.IsInf(s.Value, 0) {
			return s.Value, true
		}
	}
	return 0, false
}

func orZero(samples []promql.Sample) float64 {
	v, _ := finite(samples)
	return v
}

type tenantMetrics struct {
	CostPerHour   float64  `json:"costPerHour"`
	GPUAllocated  float64  `json:"gpuAllocated"`
	GPUQuota      *float64 `json:"gpuQuota"`
	TokensPerHour float64  `json:"tokensPerHour"`
	TokensUsed    int64    `json:"tokensUsed"`
	TokenQuota    *int64   `json:"tokenQuota"`
	Currency      string   `json:"currency"`
}

// getTenantMetrics answers GET /tenants/{tenant}/metrics. A tenant without a
// series has zeros, and null for a quota it does not have; a tenant that does
// not exist is 404, like one out of the caller's scope. The quotas come from
// the Tenant object the handler has read (null: no quota set, never "not
// scraped yet"); only the usage of the month is read from the gauge.
func getTenantMetrics(o Options) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		t, ok := existingTenant(o, w, r)
		if !ok {
			return
		}
		var qs []string
		for _, metric := range []string{metricCostPerHour, metricGPUAllocated, metricTokensRate, metricTokensUsed} {
			q, err := tenantQuery(metric, t.Name)
			if err != nil {
				writeNotFound(w)
				return
			}
			qs = append(qs, q)
		}
		res, err := vectors(r.Context(), o.Metrics, qs...)
		if err != nil {
			upstreamError(w, o.Log, r, "prometheus", metricsDown, err)
			return
		}
		out := tenantMetrics{
			CostPerHour:   orZero(res[0]),
			GPUAllocated:  orZero(res[1]),
			TokensPerHour: orZero(res[2]) * 3600,
			TokensUsed:    int64(math.Round(orZero(res[3]))),
			Currency:      o.Currency,
		}
		if n := t.Spec.TokenQuotaPerMonth; n > 0 {
			out.TokenQuota = &n
		}
		if !t.Spec.GPUQuota.IsZero() {
			v := t.Spec.GPUQuota.AsApproximateFloat64()
			out.GPUQuota = &v
		}
		writeJSON(w, http.StatusOK, out)
	}
}

type metricsOverview struct {
	CostPerHour             float64          `json:"costPerHour"`
	GPUAllocated            float64          `json:"gpuAllocated"`
	TokensPerHour           float64          `json:"tokensPerHour"`
	UnattributedCostPerHour float64          `json:"unattributedCostPerHour"`
	UnattributedGPU         float64          `json:"unattributedGpu"`
	ModelsByPhase           map[string]int64 `json:"modelsByPhase"`
	Currency                string           `json:"currency"`
}

// getMetricsOverview answers GET /metrics/overview (platform administrators):
// the totals over every tenant (_platform and _non_attribue included), the
// part nobody uses (GPUs of shared models without traffic in the last hour)
// and the number of ModelDeployments in each phase.
func getMetricsOverview(o Options) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		res, err := vectors(r.Context(), o.Metrics, queryTotalCost, queryTotalGPU, queryTotalTokens,
			queryUnattributedCost, queryUnattributedGPU,
			queryByPhase)
		if err != nil {
			upstreamError(w, o.Log, r, "prometheus", metricsDown, err)
			return
		}
		out := metricsOverview{
			CostPerHour:             orZero(res[0]),
			GPUAllocated:            orZero(res[1]),
			TokensPerHour:           orZero(res[2]) * 3600,
			UnattributedCostPerHour: orZero(res[3]),
			UnattributedGPU:         orZero(res[4]),
			ModelsByPhase:           map[string]int64{},
			Currency:                o.Currency,
		}
		for _, s := range res[5] {
			if phase := s.Labels["phase"]; phase != "" && !math.IsNaN(s.Value) && !math.IsInf(s.Value, 0) && len(out.ModelsByPhase) < maxPhases {
				out.ModelsByPhase[phase] = int64(math.Round(s.Value))
			}
		}
		writeJSON(w, http.StatusOK, out)
	}
}
