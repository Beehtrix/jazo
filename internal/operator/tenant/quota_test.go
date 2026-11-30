// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package tenant_test

import (
	"context"
	"testing"
	"time"

	eventsv1 "k8s.io/api/events/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"jazo.ai/platform/api/v1alpha1"
	"jazo.ai/platform/internal/litellm"
	"jazo.ai/platform/internal/operator/tenant"
	"jazo.ai/platform/internal/operator/testutil"
)

var noon = time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)

// quotaFixture is a fake LiteLLM holding the team of a tenant with the given
// monthly quota, and a fake Prometheus.
func quotaFixture(t *testing.T, quota int64) (*testutil.FakeLiteLLM, *testutil.FakePrometheus, *v1alpha1.Tenant) {
	t.Helper()
	lite := testutil.NewFakeLiteLLM()
	if err := lite.UpsertTeam(context.Background(), litellm.Team{ID: "acme", Alias: "Acme"}); err != nil {
		t.Fatal(err)
	}
	tn := &v1alpha1.Tenant{ObjectMeta: metav1.ObjectMeta{Name: "acme"}}
	tn.Spec.TokenQuotaPerMonth = quota
	return lite, testutil.NewFakePrometheus(), tn
}

// runQuota evaluates and applies the quota of tn at now, like the reconciler.
func runQuota(t *testing.T, lite *testutil.FakeLiteLLM, prom *testutil.FakePrometheus, tn *v1alpha1.Tenant, now time.Time) bool {
	t.Helper()
	u, err := tenant.Evaluate(context.Background(), prom, now, tn.Name)
	if err != nil {
		t.Fatal(err)
	}
	blocked, err := tenant.Apply(context.Background(), lite, tn, u)
	if err != nil {
		t.Fatal(err)
	}
	return blocked
}

func teamBlocked(t *testing.T, lite *testutil.FakeLiteLLM) bool {
	t.Helper()
	tm, err := lite.TeamInfo(context.Background(), "acme")
	if err != nil {
		t.Fatal(err)
	}
	return tm.Blocked
}

func quotaCond(tn *v1alpha1.Tenant) *metav1.Condition {
	return meta.FindStatusCondition(tn.Status.Conditions, v1alpha1.ConditionQuotaExceeded)
}

func TestQuotaQueryWindow(t *testing.T) {
	first := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name string
		now  time.Time
		want string
	}{
		{"mid month", noon, "[20880m]"}, // 14.5 days
		{"rounded up", first.Add(10*time.Minute + time.Second), "[11m]"},
		{"exact minute", first.Add(10 * time.Minute), "[10m]"},
		{"floor on the 1st", first, "[2m]"},
		{"floor below 2m", first.Add(30 * time.Second), "[2m]"},
		{"last second of month", time.Date(2026, 11, 30, 23, 59, 59, 0, time.UTC), "[43200m]"},
		{"new month restarts", time.Date(2026, 12, 1, 0, 3, 0, 0, time.UTC), "[3m]"},
		{"non UTC zone", time.Date(2026, 12, 1, 1, 3, 0, 0, time.FixedZone("x", 3600)), "[3m]"},
	} {
		want := `sum(increase(litellm_total_tokens_metric_total{namespace="jazo-gateway",team="acme"}` + tc.want + `))`
		if got := tenant.QuotaQuery("acme", tc.now); got != want {
			t.Errorf("%s: QuotaQuery = %s, want %s", tc.name, got, want)
		}
	}
}

func TestQuotaEvaluateEmptyVectorIsZero(t *testing.T) {
	u, err := tenant.Evaluate(context.Background(), testutil.NewFakePrometheus(), noon, "acme")
	if err != nil || u.Tokens != 0 || u.Month != "2026-11" {
		t.Fatalf("Evaluate = %+v, %v; want 0 tokens in 2026-11", u, err)
	}
}

func TestQuotaBlocksTeamWhenExceeded(t *testing.T) {
	lite, prom, tn := quotaFixture(t, 100)
	prom.Set(tenant.QuotaQuery("acme", noon), 150, true)

	if !runQuota(t, lite, prom, tn, noon) || !teamBlocked(t, lite) {
		t.Fatal("team not blocked at 150/100 tokens")
	}
	if tn.Status.Usage.Tokens != 150 || tn.Status.Usage.Month != "2026-11" {
		t.Errorf("status.usage = %+v", tn.Status.Usage)
	}
	if c := quotaCond(tn); c == nil || c.Status != metav1.ConditionTrue || c.Reason != v1alpha1.ReasonQuotaExceeded {
		t.Errorf("condition = %+v", c)
	}
	// Idempotent: a second pass must not call BlockTeam again.
	runQuota(t, lite, prom, tn, noon)
	if n := count(lite.Calls(), "BlockTeam"); n != 1 {
		t.Errorf("BlockTeam called %d times, want 1", n)
	}
	// The limit itself is exceeded (>=).
	prom.Set(tenant.QuotaQuery("acme", noon), 100, true)
	if !runQuota(t, lite, prom, tn, noon) {
		t.Error("usage == quota must block")
	}
}

func TestQuotaUnblocksWhenRaised(t *testing.T) {
	lite, prom, tn := quotaFixture(t, 100)
	prom.Set(tenant.QuotaQuery("acme", noon), 150, true)
	runQuota(t, lite, prom, tn, noon)

	tn.Spec.TokenQuotaPerMonth = 1000
	if runQuota(t, lite, prom, tn, noon) || teamBlocked(t, lite) {
		t.Fatal("team still blocked after the quota was raised")
	}
	if c := quotaCond(tn); c == nil || c.Status != metav1.ConditionFalse || c.Reason != v1alpha1.ReasonReconciled {
		t.Errorf("condition = %+v", c)
	}
	runQuota(t, lite, prom, tn, noon)
	if n := count(lite.Calls(), "BlockTeam"); n != 2 {
		t.Errorf("BlockTeam called %d times, want 2 (block, unblock)", n)
	}
}

func TestQuotaResetsOnNewMonth(t *testing.T) {
	lite, prom, tn := quotaFixture(t, 100)
	prom.Set(tenant.QuotaQuery("acme", noon), 150, true)
	runQuota(t, lite, prom, tn, noon)
	if !teamBlocked(t, lite) {
		t.Fatal("setup: team not blocked")
	}

	next := time.Date(2026, 12, 1, 0, 1, 0, 0, time.UTC)
	q := tenant.QuotaQuery("acme", next)
	if q != `sum(increase(litellm_total_tokens_metric_total{namespace="jazo-gateway",team="acme"}[2m]))` {
		t.Fatalf("new month query = %s, want a 2m window", q)
	}
	// The old month's answer is not served for the short window: empty vector.
	if runQuota(t, lite, prom, tn, next) || teamBlocked(t, lite) {
		t.Fatal("team still blocked in the new month")
	}
	if tn.Status.Usage.Tokens != 0 || tn.Status.Usage.Month != "2026-12" {
		t.Errorf("status.usage = %+v, want 0 tokens in 2026-12", tn.Status.Usage)
	}
}

func TestQuotaZeroMeansUnlimited(t *testing.T) {
	lite, prom, tn := quotaFixture(t, 0)
	prom.Set(tenant.QuotaQuery("acme", noon), 1e12, true)
	if runQuota(t, lite, prom, tn, noon) || teamBlocked(t, lite) {
		t.Fatal("quota 0 must never block")
	}
	if n := count(lite.Calls(), "BlockTeam"); n != 0 {
		t.Errorf("BlockTeam called %d times, want 0", n)
	}
	if c := quotaCond(tn); c == nil || c.Status != metav1.ConditionFalse {
		t.Errorf("condition = %+v", c)
	}
}

func TestQuotaPrometheusDownKeepsLastState(t *testing.T) {
	lite, prom, tn := quotaFixture(t, 100)
	prom.Set(tenant.QuotaQuery("acme", noon), 150, true)
	runQuota(t, lite, prom, tn, noon)

	prom.SetDown(true)
	_, err := tenant.Evaluate(context.Background(), prom, noon, "acme")
	if err == nil {
		t.Fatal("Evaluate must fail while Prometheus is down")
	}
	if !teamBlocked(t, lite) {
		t.Error("team unblocked by an outage")
	}
	if n := count(lite.Calls(), "BlockTeam"); n != 1 {
		t.Errorf("BlockTeam called %d times, want 1", n)
	}
}

func TestQuotaApplyLiteLLMErrors(t *testing.T) {
	lite, _, tn := quotaFixture(t, 100)
	lite.SetDown(true)
	_, err := tenant.Apply(context.Background(), lite, tn, tenant.Usage{Month: "2026-11", Tokens: 500})
	if err == nil || !litellm.IsUnavailable(err) {
		t.Fatalf("Apply while LiteLLM is down: %v", err)
	}
	if tn.Status.Usage.Tokens != 0 {
		t.Error("usage recorded although the block failed")
	}

	// No team: nothing to block, no error.
	empty := testutil.NewFakeLiteLLM()
	blocked, err := tenant.Apply(context.Background(), empty, tn, tenant.Usage{Month: "2026-11", Tokens: 500})
	if err != nil || blocked || count(empty.Calls(), "BlockTeam") != 0 {
		t.Errorf("Apply without team = %v, %v", blocked, err)
	}
}

func TestTenantQuotaEndToEnd(t *testing.T) {
	env := testutil.Start(t)
	env.Prometheus.Set(tenant.QuotaQuery("acme", env.Clock.Now()), 150, true)
	tn := newTenant("acme", "0", "m1")
	tn.Spec.TokenQuotaPerMonth = 100
	create(t, env.Client, tn)
	waitReady(t, env.Client, "acme")

	get := func() v1alpha1.Tenant {
		var cur v1alpha1.Tenant
		if err := env.Client.Get(context.Background(), client.ObjectKey{Name: "acme"}, &cur); err != nil {
			t.Fatal(err)
		}
		return cur
	}
	condStatus := func() metav1.ConditionStatus {
		cur := get()
		if c := quotaCond(&cur); c != nil {
			return c.Status
		}
		return ""
	}

	testutil.Eventually(t, timeout, func() bool {
		tm, ok := team(env, "acme")
		return ok && tm.Blocked && condStatus() == metav1.ConditionTrue
	})
	if cur := get(); cur.Status.Usage.Tokens != 150 || cur.Status.Usage.Month != "2026-11" {
		t.Errorf("status.usage = %+v", cur.Status.Usage)
	}
	if s, _ := readyReason(env.Client, "acme"); s != metav1.ConditionTrue {
		t.Errorf("Ready = %s while the quota is exceeded, want True", s)
	}

	// Raising the quota unblocks the team without waiting for a new month.
	cur := get()
	cur.Spec.TokenQuotaPerMonth = 1000
	if err := env.Client.Update(context.Background(), &cur); err != nil {
		t.Fatal(err)
	}
	testutil.Eventually(t, timeout, func() bool {
		tm, _ := team(env, "acme")
		return !tm.Blocked && condStatus() == metav1.ConditionFalse
	})

	// An outage leaves the state alone and turns the condition Unknown.
	env.Prometheus.SetDown(true)
	testutil.Eventually(t, timeout, func() bool { return condStatus() == metav1.ConditionUnknown })
	if s, _ := readyReason(env.Client, "acme"); s != metav1.ConditionTrue {
		t.Errorf("Ready = %s during a Prometheus outage, want True", s)
	}
	env.Prometheus.SetDown(false)
	testutil.Eventually(t, timeout, func() bool { return condStatus() == metav1.ConditionFalse })
}

func TestTenantQuotaOutageKeepsBlockWithoutEvents(t *testing.T) {
	env := testutil.Start(t)
	env.Prometheus.Set(tenant.QuotaQuery("acme", env.Clock.Now()), 150, true)
	tn := newTenant("acme", "0", "m1")
	tn.Spec.TokenQuotaPerMonth = 100
	create(t, env.Client, tn)
	testutil.Eventually(t, timeout, func() bool {
		tm, ok := team(env, "acme")
		return ok && tm.Blocked && hasEvent(env.Client, "acme", "Warning", v1alpha1.ReasonQuotaExceeded)
	})
	condition := func() (metav1.ConditionStatus, string) {
		var cur v1alpha1.Tenant
		if err := env.Client.Get(context.Background(), client.ObjectKey{Name: "acme"}, &cur); err != nil {
			return "", ""
		}
		if c := quotaCond(&cur); c != nil {
			return c.Status, c.Reason
		}
		return "", ""
	}
	warnings := func() int {
		var list eventsv1.EventList
		if err := env.Client.List(context.Background(), &list); err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, e := range list.Items {
			if e.Regarding.Name == "acme" && e.Type == "Warning" && e.Reason == v1alpha1.ReasonQuotaExceeded {
				n++
			}
		}
		return n
	}
	unblockEvents := func() int {
		var list eventsv1.EventList
		if err := env.Client.List(context.Background(), &list); err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, e := range list.Items {
			if e.Regarding.Name == "acme" && e.Type == "Normal" && e.Action == "Quota" {
				n++
			}
		}
		return n
	}
	before := warnings()

	env.Prometheus.SetDown(true)
	testutil.Eventually(t, timeout, func() bool {
		s, r := condition()
		return s == metav1.ConditionUnknown && r == v1alpha1.ReasonPrometheusUnavailable
	})
	time.Sleep(2 * time.Second) // several quota intervals
	if tm, _ := team(env, "acme"); !tm.Blocked {
		t.Error("team unblocked during the outage")
	}
	if n := count(env.LiteLLM.Calls(), "BlockTeam"); n != 1 {
		t.Fatalf("BlockTeam called %d times during the outage, want 1 (the initial block)", n)
	}
	if unblockEvents() != 0 {
		t.Error("unexpected unblock event during the outage")
	}

	env.Prometheus.SetDown(false)
	testutil.Eventually(t, timeout, func() bool {
		s, r := condition()
		return s == metav1.ConditionTrue && r == v1alpha1.ReasonQuotaExceeded
	})
	if n := warnings(); n != before {
		t.Errorf("QuotaExceeded warnings: %d, want %d (none on recovery)", n, before)
	}
	if n := count(env.LiteLLM.Calls(), "BlockTeam"); n != 1 {
		t.Errorf("BlockTeam called %d times, want 1", n)
	}
	if unblockEvents() != 0 {
		t.Error("unexpected unblock event after recovery")
	}
}

func TestTenantQuotaEnforcedDuringKeycloakOutage(t *testing.T) {
	env := testutil.Start(t)
	env.Keycloak.SetDown(true)
	env.Prometheus.Set(tenant.QuotaQuery("acme", env.Clock.Now()), 150, true)
	tn := newTenant("acme", "0", "m1")
	tn.Spec.TokenQuotaPerMonth = 100
	create(t, env.Client, tn)

	testutil.Eventually(t, timeout, func() bool {
		var cur v1alpha1.Tenant
		if err := env.Client.Get(context.Background(), client.ObjectKey{Name: "acme"}, &cur); err != nil {
			return false
		}
		c := quotaCond(&cur)
		tm, ok := team(env, "acme")
		s, r := readyReason(env.Client, "acme")
		return ok && tm.Blocked && c != nil && c.Status == metav1.ConditionTrue &&
			s == metav1.ConditionFalse && r == v1alpha1.ReasonKeycloakUnavailable
	})

	env.Keycloak.SetDown(false)
	waitReady(t, env.Client, "acme")
}
