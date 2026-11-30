// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package metrics_test

import (
	"strings"
	"testing"

	promtestutil "github.com/prometheus/client_golang/prometheus/testutil"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	crmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"

	"jazo.ai/platform/api/v1alpha1"
	"jazo.ai/platform/internal/operator/metrics"
)

var mdFamilies = []string{
	"jazo_modeldeployment_gpu_allocated",
	"jazo_modeldeployment_info",
	"jazo_modeldeployment_phase",
	"jazo_modeldeployment_litellm_model",
}

var tenantFamilies = []string{"jazo_tenant_token_quota", "jazo_tenant_tokens_used", "jazo_tenant_gpu_quota"}

// expect compares the series of families in the controller-runtime registry
// with want, in the text exposition format without HELP and TYPE lines.
func expect(t *testing.T, want string, families ...string) {
	t.Helper()
	var b strings.Builder
	for _, f := range families {
		// GatherAndCompare needs the metadata of every family it compares.
		if strings.Contains(want, f+"{") {
			b.WriteString("# HELP " + f + " " + help[f] + "\n# TYPE " + f + " gauge\n")
			for _, l := range strings.Split(want, "\n") {
				if strings.HasPrefix(strings.TrimSpace(l), f+"{") {
					b.WriteString(strings.TrimSpace(l) + "\n")
				}
			}
		}
	}
	if err := promtestutil.GatherAndCompare(crmetrics.Registry, strings.NewReader(b.String()), families...); err != nil {
		t.Error(err)
	}
}

var help = map[string]string{
	"jazo_modeldeployment_gpu_allocated": "GPUs reserved by the ready replicas of a ModelDeployment: GPU share of a replica times ready replicas.",
	"jazo_modeldeployment_info":          "Catalogue model, runtime and revision of a ModelDeployment (always 1).",
	"jazo_modeldeployment_phase":         "Current phase of a ModelDeployment (1 for the current phase only).",
	"jazo_modeldeployment_litellm_model": "LiteLLM model IDs registered by a ModelDeployment (always 1).",
	"jazo_tenant_token_quota":            "Monthly token quota of a tenant; absent without a quota.",
	"jazo_tenant_tokens_used":            "Tokens consumed by a tenant in the current month.",
	"jazo_tenant_gpu_quota":              "GPU quota of a tenant; absent without a quota.",
}

func md(ns, name, phase string, ready int32) *v1alpha1.ModelDeployment {
	return &v1alpha1.ModelDeployment{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name},
		Spec:       v1alpha1.ModelDeploymentSpec{Model: "qwen2.5-7b-instruct-awq"},
		Status:     v1alpha1.ModelDeploymentStatus{Phase: phase, ReadyReplicas: ready},
	}
}

func TestModelDeploymentSeries(t *testing.T) {
	m := md("jazo-models", "qwen", "Running", 2)
	metrics.SetModelDeployment(m, v1alpha1.RuntimeVLLM, "", true, 0.5, []string{"md-a", "md-b"}, "abc123")
	expect(t, `
jazo_modeldeployment_gpu_allocated{name="qwen",namespace="jazo-models",shared="true",tenant=""} 1
jazo_modeldeployment_info{model="qwen2.5-7b-instruct-awq",name="qwen",namespace="jazo-models",revision="abc123",runtime="vllm",shared="true",tenant=""} 1
jazo_modeldeployment_phase{name="qwen",namespace="jazo-models",phase="Running"} 1
jazo_modeldeployment_litellm_model{model_id="md-a",name="qwen",namespace="jazo-models"} 1
jazo_modeldeployment_litellm_model{model_id="md-b",name="qwen",namespace="jazo-models"} 1
`, mdFamilies...)

	// A phase change leaves one phase series; a removed alias its model ID.
	m.Status.Phase, m.Status.ReadyReplicas = "Pending", 0
	metrics.SetModelDeployment(m, v1alpha1.RuntimeVLLM, "", true, 0.5, []string{"md-a"}, "abc123")
	expect(t, `
jazo_modeldeployment_gpu_allocated{name="qwen",namespace="jazo-models",shared="true",tenant=""} 0
jazo_modeldeployment_info{model="qwen2.5-7b-instruct-awq",name="qwen",namespace="jazo-models",revision="abc123",runtime="vllm",shared="true",tenant=""} 1
jazo_modeldeployment_phase{name="qwen",namespace="jazo-models",phase="Pending"} 1
jazo_modeldeployment_litellm_model{model_id="md-a",name="qwen",namespace="jazo-models"} 1
`, mdFamilies...)

	metrics.DeleteModelDeployment("jazo-models", "qwen")
	expect(t, "", mdFamilies...)
}

// The series of another ModelDeployment survive a deletion, even one whose
// namespace and name concatenate to the same string.
func TestModelDeploymentDeleteKeepsOthers(t *testing.T) {
	metrics.SetModelDeployment(md("tenant-a", "b", "Running", 1), v1alpha1.RuntimeLlamaCPP, "a", false, 0, nil, "")
	metrics.SetModelDeployment(md("tenant-ab", "", "", 0), v1alpha1.RuntimeLlamaCPP, "ab", false, 0, nil, "")
	metrics.DeleteModelDeployment("tenant-ab", "")
	expect(t, `
jazo_modeldeployment_gpu_allocated{name="b",namespace="tenant-a",shared="false",tenant="a"} 0
jazo_modeldeployment_info{model="qwen2.5-7b-instruct-awq",name="b",namespace="tenant-a",revision="",runtime="llamacpp",shared="false",tenant="a"} 1
jazo_modeldeployment_phase{name="b",namespace="tenant-a",phase="Running"} 1
`, mdFamilies...)
	metrics.DeleteModelDeployment("tenant-a", "b")
	expect(t, "", mdFamilies...)
}

// A ModelDeployment without a phase (refused before any workload) has no phase series.
func TestModelDeploymentWithoutPhase(t *testing.T) {
	metrics.SetModelDeployment(md("jazo-models", "x", "Running", 0), v1alpha1.RuntimeLlamaCPP, "", true, 0.5, nil, "")
	metrics.SetModelDeployment(md("jazo-models", "x", "", 0), v1alpha1.RuntimeLlamaCPP, "", true, 0.5, nil, "")
	expect(t, `
jazo_modeldeployment_gpu_allocated{name="x",namespace="jazo-models",shared="true",tenant=""} 0
jazo_modeldeployment_info{model="qwen2.5-7b-instruct-awq",name="x",namespace="jazo-models",revision="",runtime="llamacpp",shared="true",tenant=""} 1
`, mdFamilies...)
	metrics.DeleteModelDeployment("jazo-models", "x")
	expect(t, "", mdFamilies...)
}

func TestTenantSeries(t *testing.T) {
	tn := &v1alpha1.Tenant{
		ObjectMeta: metav1.ObjectMeta{Name: "acme"},
		Spec:       v1alpha1.TenantSpec{TokenQuotaPerMonth: 1000, GPUQuota: resource.MustParse("1500m")},
		Status:     v1alpha1.TenantStatus{Usage: v1alpha1.TenantUsage{Month: "2026-11", Tokens: 150}},
	}
	metrics.SetTenant(tn)
	expect(t, `
jazo_tenant_token_quota{tenant="acme"} 1000
jazo_tenant_tokens_used{tenant="acme"} 150
jazo_tenant_gpu_quota{tenant="acme"} 1.5
`, tenantFamilies...)

	// A quota set to 0 is no quota: its series is absent.
	tn.Spec.TokenQuotaPerMonth, tn.Spec.GPUQuota = 0, resource.MustParse("0")
	metrics.SetTenant(tn)
	expect(t, `
jazo_tenant_tokens_used{tenant="acme"} 150
`, tenantFamilies...)

	metrics.DeleteTenant("acme")
	expect(t, "", tenantFamilies...)
}
