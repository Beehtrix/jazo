// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// Package metrics exposes the gauges of the JAZO operator on the
// controller-runtime registry (/metrics of the operator, scraped by the
// ServiceMonitor jazo-operator): the GPUs a ModelDeployment holds, its phase
// and its LiteLLM model IDs, and the quotas and usage of a Tenant. The cost
// model (recording rules jazo-cost) and the Grafana views read them: names
// and labels are a contract.
package metrics

import (
	"maps"
	"slices"
	"strconv"
	"sync"

	"github.com/prometheus/client_golang/prometheus"
	crmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"

	"jazo.ai/platform/api/v1alpha1"
)

var (
	gpuAllocated = gauge("jazo_modeldeployment_gpu_allocated",
		"GPUs reserved by the ready replicas of a ModelDeployment: GPU share of a replica times ready replicas.",
		"namespace", "name", "tenant", "shared")
	info = gauge("jazo_modeldeployment_info",
		"Catalogue model, runtime and revision of a ModelDeployment (always 1).",
		"namespace", "name", "tenant", "shared", "model", "runtime", "revision")
	phase = gauge("jazo_modeldeployment_phase",
		"Current phase of a ModelDeployment (1 for the current phase only).",
		"namespace", "name", "phase")
	litellmModel = gauge("jazo_modeldeployment_litellm_model",
		"LiteLLM model IDs registered by a ModelDeployment (always 1).",
		"namespace", "name", "model_id")
	tokenQuota = gauge("jazo_tenant_token_quota",
		"Monthly token quota of a tenant; absent without a quota.", "tenant")
	tokensUsed = gauge("jazo_tenant_tokens_used",
		"Tokens consumed by a tenant in the current month.", "tenant")
	gpuQuota = gauge("jazo_tenant_gpu_quota",
		"GPU quota of a tenant; absent without a quota.", "tenant")
)

func gauge(name, help string, labels ...string) *prometheus.GaugeVec {
	return prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: name, Help: help}, labels)
}

func init() {
	crmetrics.Registry.MustRegister(gpuAllocated, info, phase, litellmModel, tokenQuota, tokensUsed, gpuQuota)
}

// sample is one series and its value.
type sample struct {
	vec    *prometheus.GaugeVec
	labels prometheus.Labels
	value  float64
}

var (
	mu sync.Mutex
	// published holds the series of each object, so that the series it no
	// longer has (old phase, removed alias, quota set to 0) are deleted.
	published = map[string][]sample{}
)

// publish makes samples the series of the object key: they are set first,
// then the series key had and samples lack are deleted, so that a scrape
// never misses a series that stays.
func publish(key string, samples []sample) {
	mu.Lock()
	defer mu.Unlock()
	for _, s := range samples {
		s.vec.With(s.labels).Set(s.value)
	}
	for _, old := range published[key] {
		if !slices.ContainsFunc(samples, func(s sample) bool { return s.vec == old.vec && maps.Equal(s.labels, old.labels) }) {
			old.vec.Delete(old.labels)
		}
	}
	if len(samples) == 0 {
		delete(published, key)
		return
	}
	published[key] = samples
}

// The NUL separator cannot occur in a Kubernetes name.
func modelDeploymentKey(namespace, name string) string {
	return "modeldeployment\x00" + namespace + "\x00" + name
}

func tenantKey(name string) string { return "tenant\x00" + name }

// SetModelDeployment publishes the series of md, running runtime rt, owned by
// tenant ("" and shared for a shared instance): gpus is the GPU share of one
// replica (0 for a model without GPU), counted for each ready replica;
// modelIDs are the LiteLLM model IDs it registered; revision is the catalogue
// revision it runs. Its previous series that no longer hold are deleted.
func SetModelDeployment(md *v1alpha1.ModelDeployment, rt v1alpha1.Runtime, tenant string, shared bool, gpus float64, modelIDs []string, revision string) {
	ns, name, sh := md.Namespace, md.Name, strconv.FormatBool(shared)
	samples := []sample{
		{gpuAllocated, prometheus.Labels{"namespace": ns, "name": name, "tenant": tenant, "shared": sh}, gpus * float64(md.Status.ReadyReplicas)},
		{info, prometheus.Labels{"namespace": ns, "name": name, "tenant": tenant, "shared": sh,
			"model": md.Spec.Model, "runtime": string(rt), "revision": revision}, 1},
	}
	if md.Status.Phase != "" {
		samples = append(samples, sample{phase, prometheus.Labels{"namespace": ns, "name": name, "phase": md.Status.Phase}, 1})
	}
	for _, id := range modelIDs {
		samples = append(samples, sample{litellmModel, prometheus.Labels{"namespace": ns, "name": name, "model_id": id}, 1})
	}
	publish(modelDeploymentKey(ns, name), samples)
}

// DeleteModelDeployment deletes every series of the ModelDeployment namespace/name.
func DeleteModelDeployment(namespace, name string) {
	publish(modelDeploymentKey(namespace, name), nil)
}

// SetTenant publishes the series of t: its token usage of the month
// (status.usage) and its token and GPU quotas, absent when 0.
func SetTenant(t *v1alpha1.Tenant) {
	l := prometheus.Labels{"tenant": t.Name}
	samples := []sample{{tokensUsed, l, float64(t.Status.Usage.Tokens)}}
	if q := t.Spec.TokenQuotaPerMonth; q > 0 {
		samples = append(samples, sample{tokenQuota, l, float64(q)})
	}
	if t.Spec.GPUQuota.Sign() > 0 {
		samples = append(samples, sample{gpuQuota, l, t.Spec.GPUQuota.AsApproximateFloat64()})
	}
	publish(tenantKey(t.Name), samples)
}

// DeleteTenant deletes every series of tenant name.
func DeleteTenant(name string) {
	publish(tenantKey(name), nil)
}
