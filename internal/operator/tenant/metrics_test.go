// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package tenant_test

import (
	"context"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	eventsv1 "k8s.io/api/events/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"jazo.ai/platform/api/v1alpha1"
	"jazo.ai/platform/internal/operator/tenant"
	"jazo.ai/platform/internal/operator/testutil"
)

// The operator gauges live in the process-wide controller-runtime registry:
// each test uses tenant names of its own.

// gauge returns the value of gauge for tenant name, false when it has no series.
func gauge(t *testing.T, name, tn string) (float64, bool) {
	t.Helper()
	s := testutil.Gauge(t, name, map[string]string{"tenant": tn})
	if len(s) != 1 {
		return 0, false
	}
	return s[0].Value, true
}

func getTenant(t *testing.T, c client.Client, name string) *v1alpha1.Tenant {
	t.Helper()
	var tn v1alpha1.Tenant
	if err := c.Get(context.Background(), client.ObjectKey{Name: name}, &tn); err != nil {
		t.Fatal(err)
	}
	return &tn
}

func TestTenantMetricsFollowQuotasAndUsage(t *testing.T) {
	env := testutil.Start(t)
	const name = "gauge-acme"
	env.Prometheus.Set(tenant.QuotaQuery(name, env.Clock.Now()), 150, true)
	tn := newTenant(name, "2")
	tn.Spec.TokenQuotaPerMonth = 1000
	create(t, env.Client, tn)
	waitReady(t, env.Client, name)
	testutil.Eventually(t, timeout, func() bool {
		used, okU := gauge(t, "jazo_tenant_tokens_used", name)
		quota, okQ := gauge(t, "jazo_tenant_token_quota", name)
		gpu, okG := gauge(t, "jazo_tenant_gpu_quota", name)
		return okU && used == 150 && okQ && quota == 1000 && okG && gpu == 2
	})

	// A quota set to 0 is no quota: its series goes.
	cur := getTenant(t, env.Client, name)
	cur.Spec.TokenQuotaPerMonth, cur.Spec.GPUQuota = 0, resource.MustParse("0")
	if err := env.Client.Update(context.Background(), cur); err != nil {
		t.Fatal(err)
	}
	testutil.Eventually(t, timeout, func() bool {
		_, okQ := gauge(t, "jazo_tenant_token_quota", name)
		_, okG := gauge(t, "jazo_tenant_gpu_quota", name)
		used, okU := gauge(t, "jazo_tenant_tokens_used", name)
		return !okQ && !okG && okU && used == 150
	})

	if err := env.Client.Delete(context.Background(), cur); err != nil {
		t.Fatal(err)
	}
	testutil.Eventually(t, timeout, func() bool {
		err := env.Client.Get(context.Background(), client.ObjectKey{Name: name}, &v1alpha1.Tenant{})
		return apierrors.IsNotFound(err)
	})
	testutil.Eventually(t, timeout, func() bool {
		for _, g := range []string{"jazo_tenant_tokens_used", "jazo_tenant_token_quota", "jazo_tenant_gpu_quota"} {
			if _, ok := gauge(t, g, name); ok {
				return false
			}
		}
		return true
	})
}

// promptEvents counts the NotImplemented warnings recorded for tenant name,
// each repetition of an aggregated event included.
func promptEvents(t *testing.T, c client.Client, name string) int {
	t.Helper()
	var list eventsv1.EventList
	if err := c.List(context.Background(), &list); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range list.Items {
		if e.Regarding.Kind != "Tenant" || e.Regarding.Name != name || e.Type != corev1.EventTypeWarning ||
			e.Reason != v1alpha1.ReasonNotImplemented {
			continue
		}
		if e.Note != tenant.PromptStorageMessage {
			t.Errorf("event note = %q, want %q", e.Note, tenant.PromptStorageMessage)
		}
		if e.Series != nil {
			n += int(e.Series.Count)
		} else {
			n++
		}
	}
	return n
}

// storePrompts has no effect in J3a: the tenant is told so by the
// PromptStorage condition and one warning per generation, and stays Ready.
func TestStorePromptsReportedAsNotImplemented(t *testing.T) {
	env := testutil.Start(t)
	const name = "prompts"
	tn := newTenant(name, "0")
	tn.Spec.StorePrompts = true
	create(t, env.Client, tn)
	waitReady(t, env.Client, name)
	testutil.Eventually(t, timeout, func() bool {
		var cur v1alpha1.Tenant
		if env.Client.Get(context.Background(), client.ObjectKey{Name: name}, &cur) != nil {
			return false
		}
		c := meta.FindStatusCondition(cur.Status.Conditions, v1alpha1.ConditionPromptStorage)
		return c != nil && c.Status == metav1.ConditionFalse && c.Reason == v1alpha1.ReasonNotImplemented &&
			c.Message == "L'enregistrement des prompts n'est pas disponible dans cette version : seules les métadonnées des appels sont journalisées." &&
			c.ObservedGeneration == cur.Generation
	})
	testutil.Eventually(t, timeout, func() bool { return promptEvents(t, env.Client, name) >= 1 })
	// The quota is evaluated every 500 ms here: several reconciles, one event.
	time.Sleep(3 * time.Second)
	if n := promptEvents(t, env.Client, name); n != 1 {
		t.Errorf("%d NotImplemented events for one generation, want 1", n)
	}
	if s, r := readyReason(env.Client, name); s != metav1.ConditionTrue {
		t.Errorf("Ready = %s/%s with storePrompts, want True", s, r)
	}

	// A new generation is told again.
	cur := getTenant(t, env.Client, name)
	cur.Spec.DisplayName = "Prompts bis"
	if err := env.Client.Update(context.Background(), cur); err != nil {
		t.Fatal(err)
	}
	testutil.Eventually(t, timeout, func() bool { return promptEvents(t, env.Client, name) == 2 })

	// Back to false: the condition goes, the tenant stays Ready.
	cur = getTenant(t, env.Client, name)
	cur.Spec.StorePrompts = false
	if err := env.Client.Update(context.Background(), cur); err != nil {
		t.Fatal(err)
	}
	testutil.Eventually(t, timeout, func() bool {
		var got v1alpha1.Tenant
		return env.Client.Get(context.Background(), client.ObjectKey{Name: name}, &got) == nil &&
			meta.FindStatusCondition(got.Status.Conditions, v1alpha1.ConditionPromptStorage) == nil
	})
	waitReady(t, env.Client, name)
	time.Sleep(2 * time.Second)
	if n := promptEvents(t, env.Client, name); n != 2 {
		t.Errorf("%d NotImplemented events after storePrompts went false, want still 2", n)
	}
}
