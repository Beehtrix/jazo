// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package tenant

import (
	"context"
	"fmt"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"jazo.ai/platform/api/v1alpha1"
	"jazo.ai/platform/internal/litellm"
	"jazo.ai/platform/internal/promql"
)

// DefaultQuotaInterval is how often the token quota of a Ready tenant is evaluated.
const DefaultQuotaInterval = 60 * time.Second

// minQuotaWindow is the smallest increase() window, so that it always spans
// at least two scrapes.
const minQuotaWindow = 2 * time.Minute

// Usage is the token consumption of a tenant in one calendar month (UTC).
type Usage struct {
	// Month is the accounting month, formatted YYYY-MM.
	Month  string
	Tokens int64
}

// QuotaQuery returns the PromQL query of the tokens consumed by tenant since
// the first of the month of now (UTC), counted on the LiteLLM series of the
// jazo-gateway namespace only (another workload exporting the same metric
// name must not count). The increase window is the time since
// the month started, rounded up to the minute, with a floor of two minutes.
func QuotaQuery(tenant string, now time.Time) string {
	now = now.UTC()
	first := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	window := max((now.Sub(first) + time.Minute - 1).Truncate(time.Minute), minQuotaWindow)
	return fmt.Sprintf(`sum(increase(litellm_total_tokens_metric_total{namespace="jazo-gateway",team=%q}[%dm]))`, tenant, int64(window/time.Minute))
}

// Evaluate returns the tokens consumed by tenant in the month of now. An empty
// result (no traffic yet) is zero tokens.
func Evaluate(ctx context.Context, prom promql.API, now time.Time, tenant string) (Usage, error) {
	now = now.UTC()
	u := Usage{Month: now.Format("2006-01")}
	v, ok, err := prom.Scalar(ctx, QuotaQuery(tenant, now), now)
	if err != nil {
		return u, err
	}
	if ok && v > 0 {
		u.Tokens = int64(v + 0.5)
	}
	return u, nil
}

// Apply enforces the monthly quota of t: the LiteLLM team is blocked when the
// quota is positive and usage reached it, and unblocked otherwise. It only
// calls LiteLLM when the block state has to change, records usage in
// t.Status.Usage and sets the QuotaExceeded condition. It reports whether the
// team is blocked afterwards. It reads the team itself rather than reusing the
// one ensureTeam read: that copy predates a possible upsert and may be stale.
func Apply(ctx context.Context, lite litellm.AdminAPI, t *v1alpha1.Tenant, usage Usage) (bool, error) {
	quota := t.Spec.TokenQuotaPerMonth
	exceeded := quota > 0 && usage.Tokens >= quota

	cur, err := lite.TeamInfo(ctx, t.Name)
	switch {
	case litellm.IsNotFound(err):
		// No team yet: nothing to block; ensureTeam creates it.
		exceeded = false
	case err != nil:
		return false, err
	case cur.Blocked != exceeded:
		if err := lite.BlockTeam(ctx, t.Name, exceeded); err != nil {
			return cur.Blocked, err
		}
	}

	t.Status.Usage = v1alpha1.TenantUsage{Month: usage.Month, Tokens: usage.Tokens}
	cond := metav1.Condition{
		Type:               v1alpha1.ConditionQuotaExceeded,
		Status:             metav1.ConditionFalse,
		Reason:             v1alpha1.ReasonReconciled,
		Message:            fmt.Sprintf("%d tokens used in %s, quota %s", usage.Tokens, usage.Month, quotaText(quota)),
		ObservedGeneration: t.Generation,
	}
	if exceeded {
		cond.Status = metav1.ConditionTrue
		cond.Reason = v1alpha1.ReasonQuotaExceeded
	}
	meta.SetStatusCondition(&t.Status.Conditions, cond)
	return exceeded, nil
}

func quotaText(quota int64) string {
	if quota <= 0 {
		return "unlimited"
	}
	return fmt.Sprintf("%d", quota)
}

// quotaUnknown records that the usage could not be read: the block state is
// left as it is and the QuotaExceeded condition turns Unknown.
func quotaUnknown(t *v1alpha1.Tenant) {
	meta.SetStatusCondition(&t.Status.Conditions, metav1.Condition{
		Type:               v1alpha1.ConditionQuotaExceeded,
		Status:             metav1.ConditionUnknown,
		Reason:             v1alpha1.ReasonPrometheusUnavailable,
		Message:            "Prometheus unavailable, block state unchanged",
		ObservedGeneration: t.Generation,
	})
}
