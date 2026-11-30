// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package tenant_test

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	eventsv1 "k8s.io/api/events/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"jazo.ai/platform/api/v1alpha1"
	"jazo.ai/platform/internal/litellm"
	"jazo.ai/platform/internal/operator"
	"jazo.ai/platform/internal/operator/tenant"
	"jazo.ai/platform/internal/operator/testutil"
)

// timeout bounds every wait of this suite.
const timeout = 20 * time.Second

var queueGVK = schema.GroupVersionKind{Group: "scheduling.run.ai", Version: "v2", Kind: "Queue"}

func newTenant(name string, gpu string, models ...string) *v1alpha1.Tenant {
	return &v1alpha1.Tenant{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec: v1alpha1.TenantSpec{
			DisplayName:   "Tenant " + name,
			GPUQuota:      resource.MustParse(gpu),
			AllowedModels: models,
		},
	}
}

func create(t *testing.T, c client.Client, obj client.Object) {
	t.Helper()
	if err := c.Create(context.Background(), obj); err != nil {
		t.Fatalf("create %T %s: %v", obj, obj.GetName(), err)
	}
}

// readyReason returns the status and reason of the Ready condition of tenant name.
func readyReason(c client.Client, name string) (metav1.ConditionStatus, string) {
	var tn v1alpha1.Tenant
	if err := c.Get(context.Background(), client.ObjectKey{Name: name}, &tn); err != nil {
		return "", ""
	}
	cond := meta.FindStatusCondition(tn.Status.Conditions, v1alpha1.ConditionReady)
	if cond == nil {
		return "", ""
	}
	return cond.Status, cond.Reason
}

func waitReady(t *testing.T, c client.Client, name string) {
	t.Helper()
	testutil.Eventually(t, timeout, func() bool {
		s, r := readyReason(c, name)
		return s == metav1.ConditionTrue && r == v1alpha1.ReasonReconciled
	})
}

func team(env *testutil.Env, id string) (litellm.Team, bool) {
	for _, tm := range env.LiteLLM.Teams() {
		if tm.ID == id {
			return tm, true
		}
	}
	return litellm.Team{}, false
}

func count(calls []string, name string) int {
	n := 0
	for _, c := range calls {
		if c == name {
			n++
		}
	}
	return n
}

// hasEvent reports whether an event of type and reason regards tenant name.
func hasEvent(c client.Client, name, typ, reason string) bool {
	var list eventsv1.EventList
	if err := c.List(context.Background(), &list); err != nil {
		return false
	}
	for _, e := range list.Items {
		if e.Regarding.Kind == "Tenant" && e.Regarding.Name == name && e.Type == typ && e.Reason == reason {
			return true
		}
	}
	return false
}

func assertOwnedBy(t *testing.T, obj client.Object, tn *v1alpha1.Tenant) {
	t.Helper()
	if got := obj.GetLabels()["jazo.ai/tenant"]; got != tn.Name {
		t.Errorf("%T %s: label jazo.ai/tenant = %q, want %q", obj, obj.GetName(), got, tn.Name)
	}
	refs := obj.GetOwnerReferences()
	if len(refs) != 1 || refs[0].Kind != "Tenant" || refs[0].Name != tn.Name || refs[0].UID != tn.UID ||
		refs[0].Controller == nil || !*refs[0].Controller {
		t.Errorf("%T %s: ownerReferences = %+v, want a controller reference to Tenant %s", obj, obj.GetName(), refs, tn.Name)
	}
}

func TestTenantCreatesNamespaceQuotaPoliciesTeamGroup(t *testing.T) {
	env := testutil.Start(t)
	ctx := context.Background()
	create(t, env.Client, newTenant("acme", "2", "llama-3-8b"))
	waitReady(t, env.Client, "acme")

	var tn v1alpha1.Tenant
	if err := env.Client.Get(ctx, client.ObjectKey{Name: "acme"}, &tn); err != nil {
		t.Fatal(err)
	}
	if tn.Status.Namespace != "tenant-acme" {
		t.Errorf("status.namespace = %q, want tenant-acme", tn.Status.Namespace)
	}
	if !slices.Contains(tn.Finalizers, "jazo.ai/tenant") {
		t.Errorf("finalizers = %v, want jazo.ai/tenant", tn.Finalizers)
	}

	var ns corev1.Namespace
	if err := env.Client.Get(ctx, client.ObjectKey{Name: "tenant-acme"}, &ns); err != nil {
		t.Fatalf("namespace: %v", err)
	}
	assertOwnedBy(t, &ns, &tn)
	if got := ns.Labels["pod-security.kubernetes.io/enforce"]; got != "baseline" {
		t.Errorf("namespace pod-security label = %q, want baseline", got)
	}

	var rq corev1.ResourceQuota
	if err := env.Client.Get(ctx, client.ObjectKey{Namespace: "tenant-acme", Name: "jazo-gpu"}, &rq); err != nil {
		t.Fatalf("resource quota: %v", err)
	}
	assertOwnedBy(t, &rq, &tn)
	if got := rq.Spec.Hard["requests.nvidia.com/gpu"]; got.Cmp(resource.MustParse("2")) != 0 {
		t.Errorf("quota requests.nvidia.com/gpu = %s, want 2", got.String())
	}

	var deny networkingv1.NetworkPolicy
	if err := env.Client.Get(ctx, client.ObjectKey{Namespace: "tenant-acme", Name: "default-deny"}, &deny); err != nil {
		t.Fatalf("default-deny: %v", err)
	}
	assertOwnedBy(t, &deny, &tn)
	if len(deny.Spec.PodSelector.MatchLabels)+len(deny.Spec.PodSelector.MatchExpressions) != 0 ||
		!slices.Equal(deny.Spec.PolicyTypes, []networkingv1.PolicyType{networkingv1.PolicyTypeIngress, networkingv1.PolicyTypeEgress}) ||
		len(deny.Spec.Ingress)+len(deny.Spec.Egress) != 0 {
		t.Errorf("default-deny spec = %+v, want every pod, ingress and egress, no rule", deny.Spec)
	}

	var allow networkingv1.NetworkPolicy
	if err := env.Client.Get(ctx, client.ObjectKey{Namespace: "tenant-acme", Name: "allow-platform"}, &allow); err != nil {
		t.Fatalf("allow-platform: %v", err)
	}
	assertOwnedBy(t, &allow, &tn)
	egressTo := map[string][]string{} // namespace -> "proto/port"
	for _, rule := range allow.Spec.Egress {
		for _, peer := range rule.To {
			nsName := peer.NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"]
			for _, p := range rule.Ports {
				egressTo[nsName] = append(egressTo[nsName], string(*p.Protocol)+"/"+p.Port.String())
			}
		}
	}
	if got := egressTo["kube-system"]; !slices.Equal(got, []string{"UDP/53", "TCP/53"}) {
		t.Errorf("egress to kube-system = %v, want [UDP/53 TCP/53]", got)
	}
	if got := egressTo["jazo-gateway"]; !slices.Equal(got, []string{"TCP/4000"}) {
		t.Errorf("egress to jazo-gateway = %v, want [TCP/4000]", got)
	}
	var ingressFrom []string
	for _, rule := range allow.Spec.Ingress {
		for _, peer := range rule.From {
			ingressFrom = append(ingressFrom, peer.NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"])
		}
	}
	if !slices.Equal(ingressFrom, []string{"jazo-gateway", "jazo-monitoring"}) {
		t.Errorf("ingress from = %v, want [jazo-gateway jazo-monitoring]", ingressFrom)
	}

	got, ok := team(env, "acme")
	want := litellm.Team{ID: "acme", Alias: "Tenant acme", Models: []string{"llama-3-8b"}}
	if !ok || got.ID != want.ID || got.Alias != want.Alias || !slices.Equal(got.Models, want.Models) || got.Blocked {
		t.Errorf("LiteLLM team = %+v (found %v), want %+v", got, ok, want)
	}
	if want := []string{"tenants", "tenants/acme", tenant.AdminGroupPath("acme"), tenant.ViewerGroupPath("acme")}; !slices.Equal(env.Keycloak.Groups(), want) {
		t.Errorf("Keycloak groups = %v, want %v", env.Keycloak.Groups(), want)
	}
	testutil.Eventually(t, timeout, func() bool {
		return hasEvent(env.Client, "acme", corev1.EventTypeNormal, v1alpha1.ReasonReconciled)
	})

	// A reconcile with nothing to change reads the team but does not write it again.
	upserts := count(env.LiteLLM.Calls(), "UpsertTeam")
	infos := count(env.LiteLLM.Calls(), "TeamInfo")
	tn.Annotations = map[string]string{"test.jazo.ai/poke": "1"}
	if err := env.Client.Update(ctx, &tn); err != nil {
		t.Fatal(err)
	}
	testutil.Eventually(t, timeout, func() bool { return count(env.LiteLLM.Calls(), "TeamInfo") > infos })
	if got := count(env.LiteLLM.Calls(), "UpsertTeam"); got != upserts {
		t.Errorf("UpsertTeam calls after a no-op reconcile = %d, want %d", got, upserts)
	}
}

func TestTenantWithoutGPUQuotaHasNoResourceQuota(t *testing.T) {
	env := testutil.Start(t)
	ctx := context.Background()
	create(t, env.Client, newTenant("solo", "0"))
	waitReady(t, env.Client, "solo")

	key := client.ObjectKey{Namespace: "tenant-solo", Name: "jazo-gpu"}
	if err := env.Client.Get(ctx, key, &corev1.ResourceQuota{}); !apierrors.IsNotFound(err) {
		t.Fatalf("resource quota of a tenant without GPU quota: err = %v, want not found", err)
	}

	// Raising the quota creates it; dropping it back to zero removes it.
	var tn v1alpha1.Tenant
	if err := env.Client.Get(ctx, client.ObjectKey{Name: "solo"}, &tn); err != nil {
		t.Fatal(err)
	}
	tn.Spec.GPUQuota = resource.MustParse("1")
	if err := env.Client.Update(ctx, &tn); err != nil {
		t.Fatal(err)
	}
	testutil.Eventually(t, timeout, func() bool { return env.Client.Get(ctx, key, &corev1.ResourceQuota{}) == nil })

	if err := env.Client.Get(ctx, client.ObjectKey{Name: "solo"}, &tn); err != nil {
		t.Fatal(err)
	}
	tn.Spec.GPUQuota = resource.MustParse("0")
	if err := env.Client.Update(ctx, &tn); err != nil {
		t.Fatal(err)
	}
	testutil.Eventually(t, timeout, func() bool {
		return apierrors.IsNotFound(env.Client.Get(ctx, key, &corev1.ResourceQuota{}))
	})
}

func TestTenantUpdateAllowedModelsUpdatesTeam(t *testing.T) {
	env := testutil.Start(t)
	ctx := context.Background()
	env.Prometheus.Set(tenant.QuotaQuery("acme", env.Clock.Now()), 150, true)
	acme := newTenant("acme", "0", "m1")
	acme.Spec.TokenQuotaPerMonth = 100
	create(t, env.Client, acme)
	waitReady(t, env.Client, "acme")

	// The quota evaluation owns Blocked: the block must survive an update of the tenant.
	testutil.Eventually(t, timeout, func() bool {
		tm, ok := team(env, "acme")
		return ok && tm.Blocked
	})
	var tn v1alpha1.Tenant
	if err := env.Client.Get(ctx, client.ObjectKey{Name: "acme"}, &tn); err != nil {
		t.Fatal(err)
	}
	tn.Spec.AllowedModels = []string{"m1", "m2"}
	if err := env.Client.Update(ctx, &tn); err != nil {
		t.Fatal(err)
	}
	testutil.Eventually(t, timeout, func() bool {
		tm, ok := team(env, "acme")
		return ok && slices.Equal(tm.Models, []string{"m1", "m2"})
	})
	if tm, _ := team(env, "acme"); !tm.Blocked {
		t.Errorf("team after the update: Blocked = false, want the block kept")
	}

	// The model list is a set: a reordering is not an update of the team.
	upserts := count(env.LiteLLM.Calls(), "UpsertTeam")
	if err := env.Client.Get(ctx, client.ObjectKey{Name: "acme"}, &tn); err != nil {
		t.Fatal(err)
	}
	tn.Spec.AllowedModels = []string{"m2", "m1"}
	if err := env.Client.Update(ctx, &tn); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Second) // several reconcile passes (quota interval 500 ms)
	if n := count(env.LiteLLM.Calls(), "UpsertTeam"); n != upserts {
		t.Errorf("UpsertTeam called %d times after a reordering, want %d", n, upserts)
	}
}

func TestTenantLiteLLMDownSetsConditionAndRetries(t *testing.T) {
	env := testutil.Start(t)
	env.LiteLLM.SetDown(true)
	create(t, env.Client, newTenant("acme", "0", "m1"))

	testutil.Eventually(t, timeout, func() bool {
		s, r := readyReason(env.Client, "acme")
		return s == metav1.ConditionFalse && r == v1alpha1.ReasonLiteLLMUnavailable
	})
	testutil.Eventually(t, timeout, func() bool {
		return hasEvent(env.Client, "acme", corev1.EventTypeWarning, v1alpha1.ReasonLiteLLMUnavailable)
	})
	var tn v1alpha1.Tenant
	if err := env.Client.Get(context.Background(), client.ObjectKey{Name: "acme"}, &tn); err != nil {
		t.Fatal(err)
	}
	if tn.Status.Namespace != "tenant-acme" {
		t.Errorf("status.namespace while LiteLLM is down = %q, want tenant-acme (the namespace exists)", tn.Status.Namespace)
	}

	// Recovery needs no change to the Tenant: the reconciler requeues itself.
	env.LiteLLM.SetDown(false)
	waitReady(t, env.Client, "acme")
	if _, ok := team(env, "acme"); !ok {
		t.Error("LiteLLM team missing after recovery")
	}
}

func TestTenantDeleteRevokesChildrenThenTeamAndGroup(t *testing.T) {
	env := testutil.Start(t)
	ctx := context.Background()
	create(t, env.Client, newTenant("acme", "1", "m1"))
	waitReady(t, env.Client, "acme")

	// The ApiKey and the ModelDeployment carry their own finalizers (their
	// key and models are revoked in LiteLLM first).
	create(t, env.Client, &v1alpha1.ApiKey{
		ObjectMeta: metav1.ObjectMeta{Namespace: "tenant-acme", Name: "ci"},
		Spec:       v1alpha1.ApiKeySpec{Models: []string{"m1"}},
	})
	create(t, env.Client, &v1alpha1.ModelDeployment{
		ObjectMeta: metav1.ObjectMeta{Namespace: "tenant-acme", Name: "m1"},
		Spec:       v1alpha1.ModelDeploymentSpec{Model: "m1"},
	})

	// Observe the cluster at the first call of each external revocation. A
	// second finalize pass may repeat both calls (the cached Tenant can still
	// carry the finalizer after it was removed); they are idempotent.
	var (
		mu                sync.Mutex
		childrenAtTeamDel = -1
		nsDeletingAtGroup *bool
	)
	env.Journal.OnRecord(func(entry string) {
		switch entry {
		case "LiteLLM.DeleteTeam":
			var keys v1alpha1.ApiKeyList
			var models v1alpha1.ModelDeploymentList
			if env.Client.List(ctx, &keys, client.InNamespace("tenant-acme")) != nil ||
				env.Client.List(ctx, &models, client.InNamespace("tenant-acme")) != nil {
				return
			}
			mu.Lock()
			if childrenAtTeamDel < 0 {
				childrenAtTeamDel = len(keys.Items) + len(models.Items)
			}
			mu.Unlock()
		case "Keycloak.DeleteGroup":
			var ns corev1.Namespace
			if env.Client.Get(ctx, client.ObjectKey{Name: "tenant-acme"}, &ns) != nil {
				return
			}
			deleting := ns.DeletionTimestamp != nil
			mu.Lock()
			if nsDeletingAtGroup == nil {
				nsDeletingAtGroup = &deleting
			}
			mu.Unlock()
		}
	})

	if err := env.Client.Delete(ctx, &v1alpha1.Tenant{ObjectMeta: metav1.ObjectMeta{Name: "acme"}}); err != nil {
		t.Fatal(err)
	}
	testutil.Eventually(t, timeout, func() bool {
		return apierrors.IsNotFound(env.Client.Get(ctx, client.ObjectKey{Name: "acme"}, &v1alpha1.Tenant{}))
	})

	// Copy the observations, then release mu: a later finalize pass may still
	// run the hook while holding a fake's lock, which the checks below take.
	env.Journal.OnRecord(nil)
	mu.Lock()
	children, nsDeleting := childrenAtTeamDel, nsDeletingAtGroup
	mu.Unlock()
	if children != 0 {
		t.Errorf("ApiKey + ModelDeployment objects left when DeleteTeam was called = %d, want 0", children)
	}
	if nsDeleting == nil || *nsDeleting {
		t.Errorf("namespace not observed alive when DeleteGroup was first called (deleting: %v), want it deleted after", deref(nsDeleting))
	}
	var revocations []string
	for _, e := range env.Journal.Entries() {
		if e == "LiteLLM.DeleteTeam" || e == "Keycloak.DeleteGroup" {
			revocations = append(revocations, e)
		}
	}
	if len(revocations) < 2 || !slices.Equal(revocations[:2], []string{"LiteLLM.DeleteTeam", "Keycloak.DeleteGroup"}) {
		t.Errorf("revocation calls = %v, want LiteLLM.DeleteTeam then Keycloak.DeleteGroup", revocations)
	}
	if _, ok := team(env, "acme"); ok {
		t.Error("LiteLLM team still present")
	}
	// The shared parent group "tenants" stays; the tenant group and its subgroups go.
	if g := env.Keycloak.Groups(); !slices.Equal(g, []string{"tenants"}) {
		t.Errorf("Keycloak groups after the deletion = %v, want only tenants", g)
	}
	// envtest runs no namespace controller: the namespace stays Terminating.
	var ns corev1.Namespace
	if err := env.Client.Get(ctx, client.ObjectKey{Name: "tenant-acme"}, &ns); err == nil && ns.DeletionTimestamp == nil {
		t.Error("namespace tenant-acme not deleted")
	}
}

// With a one-hour retry delay, the tenant finalizer can only finish within the
// test timeout if the deletion of its last ApiKey enqueues the Tenant.
func TestTenantDeleteReactsToApiKeyDeletion(t *testing.T) {
	env := testutil.Start(t, func(o *operator.Options) { o.RetryAfter = time.Hour })
	ctx := context.Background()
	create(t, env.Client, newTenant("acme", "0", "m1"))
	waitReady(t, env.Client, "acme")
	create(t, env.Client, &v1alpha1.ApiKey{
		ObjectMeta: metav1.ObjectMeta{Namespace: "tenant-acme", Name: "ci"},
		Spec:       v1alpha1.ApiKeySpec{Models: []string{"m1"}},
	})
	testutil.Eventually(t, timeout, func() bool {
		var ak v1alpha1.ApiKey
		return env.Client.Get(ctx, client.ObjectKey{Namespace: "tenant-acme", Name: "ci"}, &ak) == nil &&
			meta.IsStatusConditionTrue(ak.Status.Conditions, v1alpha1.ConditionReady)
	})

	if err := env.Client.Delete(ctx, &v1alpha1.Tenant{ObjectMeta: metav1.ObjectMeta{Name: "acme"}}); err != nil {
		t.Fatal(err)
	}
	testutil.Eventually(t, timeout, func() bool {
		return apierrors.IsNotFound(env.Client.Get(ctx, client.ObjectKey{Name: "acme"}, &v1alpha1.Tenant{}))
	})
	if keys := env.LiteLLM.Keys(); len(keys) != 0 {
		t.Errorf("LiteLLM keys = %+v, want none", keys)
	}
}

// With a one-hour retry delay, the tenant finalizer can only finish within the
// test timeout if the deletion of its last ModelDeployment enqueues the Tenant.
func TestTenantDeleteReactsToModelDeploymentDeletion(t *testing.T) {
	env := testutil.Start(t, func(o *operator.Options) { o.RetryAfter = time.Hour })
	ctx := context.Background()
	create(t, env.Client, newTenant("acme", "0", "m1"))
	waitReady(t, env.Client, "acme")
	create(t, env.Client, &v1alpha1.ModelDeployment{
		ObjectMeta: metav1.ObjectMeta{Namespace: "tenant-acme", Name: "qwen"},
		Spec:       v1alpha1.ModelDeploymentSpec{Model: "qwen2.5-0.5b-instruct"},
	})
	testutil.Eventually(t, timeout, func() bool {
		var md v1alpha1.ModelDeployment
		return env.Client.Get(ctx, client.ObjectKey{Namespace: "tenant-acme", Name: "qwen"}, &md) == nil &&
			meta.IsStatusConditionTrue(md.Status.Conditions, v1alpha1.ConditionReady)
	})

	if err := env.Client.Delete(ctx, &v1alpha1.Tenant{ObjectMeta: metav1.ObjectMeta{Name: "acme"}}); err != nil {
		t.Fatal(err)
	}
	testutil.Eventually(t, timeout, func() bool {
		return apierrors.IsNotFound(env.Client.Get(ctx, client.ObjectKey{Name: "acme"}, &v1alpha1.Tenant{}))
	})
	if models := env.LiteLLM.Models(); len(models) != 0 {
		t.Errorf("LiteLLM models = %+v, want none", models)
	}
}

// Tenant queues are cluster-scoped and share their namespace with the platform
// queues: a tenant named like the root queue must neither rewrite nor delete it.
func TestTenantNamedJazoLeavesTheRootQueueAlone(t *testing.T) {
	env := testutil.Start(t)
	ctx := context.Background()
	root := &unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{"name": "jazo"},
		"spec": map[string]any{"resources": map[string]any{
			"gpu":    map[string]any{"quota": int64(-1), "overQuotaWeight": int64(1), "limit": int64(-1)},
			"cpu":    map[string]any{"quota": int64(-1), "overQuotaWeight": int64(1), "limit": int64(-1)},
			"memory": map[string]any{"quota": int64(-1), "overQuotaWeight": int64(1), "limit": int64(-1)},
		}},
	}}
	root.SetGroupVersionKind(queueGVK)
	create(t, env.Client, root)
	get := func(name string) (*unstructured.Unstructured, error) {
		q := &unstructured.Unstructured{}
		q.SetGroupVersionKind(queueGVK)
		return q, env.Client.Get(ctx, client.ObjectKey{Name: name}, q)
	}

	create(t, env.Client, newTenant("jazo", "1"))
	waitReady(t, env.Client, "jazo")
	tq, err := get("tenant-jazo")
	if err != nil {
		t.Fatalf("queue tenant-jazo: %v", err)
	}
	if v, _, _ := unstructured.NestedString(tq.Object, "spec", "parentQueue"); v != "jazo" {
		t.Errorf("tenant-jazo parentQueue = %q, want jazo", v)
	}
	r, err := get("jazo")
	if err != nil {
		t.Fatalf("root queue: %v", err)
	}
	if _, has, _ := unstructured.NestedString(r.Object, "spec", "parentQueue"); has {
		t.Error("the root queue jazo got a parentQueue: the tenant rewrote it")
	}

	if err := env.Client.Delete(ctx, &v1alpha1.Tenant{ObjectMeta: metav1.ObjectMeta{Name: "jazo"}}); err != nil {
		t.Fatal(err)
	}
	testutil.Eventually(t, timeout, func() bool {
		return apierrors.IsNotFound(env.Client.Get(ctx, client.ObjectKey{Name: "jazo"}, &v1alpha1.Tenant{}))
	})
	if _, err := get("tenant-jazo"); !apierrors.IsNotFound(err) {
		t.Errorf("queue tenant-jazo after the deletion: err = %v, want not found", err)
	}
	if _, err := get("jazo"); err != nil {
		t.Errorf("root queue jazo after the tenant deletion: %v, want untouched", err)
	}
}

// The vendored KAI Queue CRD is always installed in envtest, so the production
// detector (operator.Options.HasKAI nil: RESTMapper lookup) reports KAI present.
// The absent case is driven by injecting HasKAI = false, as on a cluster
// without KAI.
func TestTenantCreatesKAIQueueOnlyWhenCRDPresent(t *testing.T) {
	// The queue of a tenant is named like its namespace: tenant-<name>.
	queue := func(env *testutil.Env) (*unstructured.Unstructured, error) {
		q := &unstructured.Unstructured{}
		q.SetGroupVersionKind(queueGVK)
		return q, env.Client.Get(context.Background(), client.ObjectKey{Name: "tenant-acme"}, q)
	}

	t.Run("absent", func(t *testing.T) {
		env := testutil.Start(t, func(o *operator.Options) { o.HasKAI = func() bool { return false } })
		create(t, env.Client, newTenant("acme", "2"))
		waitReady(t, env.Client, "acme")
		if _, err := queue(env); !apierrors.IsNotFound(err) {
			t.Fatalf("queue without KAI: err = %v, want not found", err)
		}
	})

	// The queue of a tenant hangs from the jazo root queue and carries the GPU
	// quota of the tenant: fractional (0.5), whole (2) and zero (the chat tenant
	// is created without quota: the field must be the number 0, not absent).
	for _, gpu := range []string{"0.5", "2", "0"} {
		t.Run("present with gpuQuota "+gpu, func(t *testing.T) {
			env := testutil.Start(t) // production detector, KAI CRD vendored
			create(t, env.Client, newTenant("acme", gpu))
			waitReady(t, env.Client, "acme")
			q, err := queue(env)
			if err != nil {
				t.Fatalf("queue: %v", err)
			}
			var tn v1alpha1.Tenant
			if err := env.Client.Get(context.Background(), client.ObjectKey{Name: "acme"}, &tn); err != nil {
				t.Fatal(err)
			}
			assertOwnedBy(t, q, &tn)
			if v, _, _ := unstructured.NestedString(q.Object, "spec", "parentQueue"); v != "jazo" {
				t.Errorf("spec.parentQueue = %q, want jazo", v)
			}
			if v, _, _ := unstructured.NestedString(q.Object, "spec", "displayName"); v != "Tenant acme" {
				t.Errorf("spec.displayName = %q, want Tenant acme", v)
			}
			quota := resource.MustParse(gpu)
			wantGPU := quota.AsApproximateFloat64()
			want := map[string]map[string]float64{
				"gpu":    {"quota": wantGPU, "overQuotaWeight": 1, "limit": -1},
				"cpu":    {"quota": -1, "overQuotaWeight": 1, "limit": -1},
				"memory": {"quota": -1, "overQuotaWeight": 1, "limit": -1},
			}
			for res, fields := range want {
				for f, w := range fields {
					got, ok := number(q.Object, "spec", "resources", res, f)
					if !ok || got != w {
						t.Errorf("spec.resources.%s.%s = %v (set %v), want %v", res, f, got, ok, w)
					}
				}
			}
		})
	}

	t.Run("follows gpuQuota", func(t *testing.T) {
		env := testutil.Start(t)
		ctx := context.Background()
		create(t, env.Client, newTenant("acme", "1"))
		waitReady(t, env.Client, "acme")
		var tn v1alpha1.Tenant
		if err := env.Client.Get(ctx, client.ObjectKey{Name: "acme"}, &tn); err != nil {
			t.Fatal(err)
		}
		tn.Spec.GPUQuota = resource.MustParse("0.5")
		if err := env.Client.Update(ctx, &tn); err != nil {
			t.Fatal(err)
		}
		testutil.Eventually(t, timeout, func() bool {
			q, err := queue(env)
			if err != nil {
				return false
			}
			got, ok := number(q.Object, "spec", "resources", "gpu", "quota")
			return ok && got == 0.5
		})
	})
}

// number reads a JSON number that the decoder may have returned as int64 or float64.
func number(obj map[string]any, fields ...string) (float64, bool) {
	v, ok, err := unstructured.NestedFieldNoCopy(obj, fields...)
	if !ok || err != nil {
		return 0, false
	}
	switch n := v.(type) {
	case int64:
		return float64(n), true
	case float64:
		return n, true
	}
	return 0, false
}

func deref(b *bool) any {
	if b == nil {
		return "not observed"
	}
	return *b
}

// The namespace tenant-<name> must be a DNS label: the API server refuses a
// Tenant name it could not derive one from.
func TestTenantNameRules(t *testing.T) {
	env := testutil.Start(t)
	for name, want := range map[string]string{
		strings.Repeat("a", 57): "tenant name must be at most 56 characters",
		"a.b":                   "tenant name must be a DNS label",
	} {
		err := env.Client.Create(context.Background(), newTenant(name, "0"))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("create Tenant %q: err = %v, want %q", name, err, want)
		}
	}
	create(t, env.Client, newTenant(strings.Repeat("a", 56), "0"))
}

func TestTenantGroupPaths(t *testing.T) {
	if got := tenant.AdminGroupPath("acme"); got != "tenants/acme/acme.admins" {
		t.Errorf("AdminGroupPath = %q", got)
	}
	if got := tenant.ViewerGroupPath("acme"); got != "tenants/acme/acme.viewers" {
		t.Errorf("ViewerGroupPath = %q", got)
	}
}

// A tenant created before J3b has no role subgroups: the next reconcile adds them.
func TestTenantExistingWithoutRoleGroupsReceivesThem(t *testing.T) {
	env := testutil.Start(t)
	ctx := context.Background()
	create(t, env.Client, newTenant("acme", "0"))
	waitReady(t, env.Client, "acme")
	if err := env.Keycloak.DeleteGroup(ctx, tenant.AdminGroupPath("acme")); err != nil {
		t.Fatal(err)
	}
	if err := env.Keycloak.DeleteGroup(ctx, tenant.ViewerGroupPath("acme")); err != nil {
		t.Fatal(err)
	}
	if g := env.Keycloak.Groups(); !slices.Equal(g, []string{"tenants", "tenants/acme"}) {
		t.Fatalf("groups after removal = %v", g)
	}

	// An annotation change triggers a new reconcile of the Tenant.
	var tn v1alpha1.Tenant
	if err := env.Client.Get(ctx, client.ObjectKey{Name: "acme"}, &tn); err != nil {
		t.Fatal(err)
	}
	tn.Annotations = map[string]string{"test/poke": "1"}
	if err := env.Client.Update(ctx, &tn); err != nil {
		t.Fatal(err)
	}
	testutil.Eventually(t, timeout, func() bool {
		return slices.Contains(env.Keycloak.Groups(), tenant.AdminGroupPath("acme")) &&
			slices.Contains(env.Keycloak.Groups(), tenant.ViewerGroupPath("acme"))
	})
}

// platform-admins is the name of the platform administrators group: a Tenant
// called so stays not Ready and creates nothing.
func TestTenantReservedNameCreatesNothing(t *testing.T) {
	env := testutil.Start(t)
	ctx := context.Background()
	create(t, env.Client, newTenant("platform-admins", "1", "m1"))
	testutil.Eventually(t, timeout, func() bool {
		s, r := readyReason(env.Client, "platform-admins")
		return s == metav1.ConditionFalse && r == v1alpha1.ReasonReservedName
	})
	if g := env.Keycloak.Groups(); len(g) != 0 {
		t.Errorf("Keycloak groups = %v, want none", g)
	}
	if calls := env.Keycloak.Calls(); len(calls) != 0 {
		t.Errorf("Keycloak calls = %v, want none", calls)
	}
	if _, ok := team(env, "platform-admins"); ok {
		t.Error("LiteLLM team created for a reserved name")
	}
	var ns corev1.Namespace
	if err := env.Client.Get(ctx, client.ObjectKey{Name: "tenant-platform-admins"}, &ns); !apierrors.IsNotFound(err) {
		t.Errorf("namespace tenant-platform-admins: err = %v, want NotFound", err)
	}
	var tn v1alpha1.Tenant
	if err := env.Client.Get(ctx, client.ObjectKey{Name: "platform-admins"}, &tn); err != nil {
		t.Fatal(err)
	}
	if len(tn.Finalizers) != 0 {
		t.Errorf("finalizers = %v, want none", tn.Finalizers)
	}
}

// withAPIAccount sets the flag --api-service-account of the operator.
func withAPIAccount(v string) testutil.Option {
	return func(o *operator.Options) { o.APIServiceAccount = v }
}

const apiAccount = "jazo-console/jazo-api"

// getKeyAccess reads the Role and the RoleBinding jazo-api-keys of namespace ns.
func getKeyAccess(c client.Client, ns string) (*rbacv1.Role, *rbacv1.RoleBinding, error) {
	ctx := context.Background()
	var role rbacv1.Role
	if err := c.Get(ctx, client.ObjectKey{Namespace: ns, Name: "jazo-api-keys"}, &role); err != nil {
		return nil, nil, err
	}
	var rb rbacv1.RoleBinding
	if err := c.Get(ctx, client.ObjectKey{Namespace: ns, Name: "jazo-api-keys"}, &rb); err != nil {
		return nil, nil, err
	}
	return &role, &rb, nil
}

func TestTenantGrantsTheAPIReadOfItsKeySecrets(t *testing.T) {
	env := testutil.Start(t, withAPIAccount(apiAccount))
	create(t, env.Client, newTenant("acme", "0", "m1"))
	waitReady(t, env.Client, "acme")
	var tn v1alpha1.Tenant
	if err := env.Client.Get(context.Background(), client.ObjectKey{Name: "acme"}, &tn); err != nil {
		t.Fatal(err)
	}
	testutil.Eventually(t, timeout, func() bool { _, _, err := getKeyAccess(env.Client, "tenant-acme"); return err == nil })
	role, rb, _ := getKeyAccess(env.Client, "tenant-acme")
	assertOwnedBy(t, role, &tn)
	assertOwnedBy(t, rb, &tn)
	// Exactly `get` on secrets: no list, no watch, no other resource.
	want := []rbacv1.PolicyRule{{APIGroups: []string{""}, Resources: []string{"secrets"}, Verbs: []string{"get"}}}
	if !equalRules(role.Rules, want) {
		t.Errorf("Role rules = %+v, want %+v", role.Rules, want)
	}
	if rb.RoleRef.Kind != "Role" || rb.RoleRef.Name != "jazo-api-keys" || rb.RoleRef.APIGroup != rbacv1.GroupName {
		t.Errorf("roleRef = %+v", rb.RoleRef)
	}
	if len(rb.Subjects) != 1 || rb.Subjects[0].Kind != rbacv1.ServiceAccountKind ||
		rb.Subjects[0].Name != "jazo-api" || rb.Subjects[0].Namespace != "jazo-console" {
		t.Errorf("subjects = %+v, want the ServiceAccount jazo-console/jazo-api only", rb.Subjects)
	}
}

func equalRules(a, b []rbacv1.PolicyRule) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !slices.Equal(a[i].APIGroups, b[i].APIGroups) || !slices.Equal(a[i].Resources, b[i].Resources) ||
			!slices.Equal(a[i].Verbs, b[i].Verbs) || len(a[i].ResourceNames) != len(b[i].ResourceNames) {
			return false
		}
	}
	return true
}

func TestTenantWithoutAPIAccountFlagGrantsNothing(t *testing.T) {
	env := testutil.Start(t)
	create(t, env.Client, newTenant("acme", "0", "m1"))
	waitReady(t, env.Client, "acme")
	var roles rbacv1.RoleList
	if err := env.Client.List(context.Background(), &roles, client.InNamespace("tenant-acme")); err != nil {
		t.Fatal(err)
	}
	var bindings rbacv1.RoleBindingList
	if err := env.Client.List(context.Background(), &bindings, client.InNamespace("tenant-acme")); err != nil {
		t.Fatal(err)
	}
	if len(roles.Items) != 0 || len(bindings.Items) != 0 {
		t.Errorf("flag empty: %d Roles and %d RoleBindings created, want none", len(roles.Items), len(bindings.Items))
	}
}

// A Role and a RoleBinding that the Tenant controls and that the flag no
// longer asks for (a previous run) are removed; one that it does not control
// is left alone.
func TestTenantWithoutAPIAccountFlagRemovesWhatItOwned(t *testing.T) {
	env := testutil.Start(t)
	ctx := context.Background()
	create(t, env.Client, newTenant("acme", "0", "m1"))
	waitReady(t, env.Client, "acme")
	var tn v1alpha1.Tenant
	if err := env.Client.Get(ctx, client.ObjectKey{Name: "acme"}, &tn); err != nil {
		t.Fatal(err)
	}
	ctrlRef := metav1.OwnerReference{APIVersion: v1alpha1.GroupVersion.String(), Kind: "Tenant", Name: "acme", UID: tn.UID, Controller: ptrTrue()}
	create(t, env.Client, &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Namespace: "tenant-acme", Name: "jazo-api-keys", OwnerReferences: []metav1.OwnerReference{ctrlRef}}})
	create(t, env.Client, &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Namespace: "tenant-acme", Name: "jazo-api-keys", OwnerReferences: []metav1.OwnerReference{ctrlRef}},
		RoleRef: rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: "jazo-api-keys"}})
	create(t, env.Client, &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Namespace: "tenant-acme", Name: "somebody-elses"}})
	// A spec change makes the Tenant reconcile again.
	tn.Spec.DisplayName = "Acme again"
	if err := env.Client.Update(ctx, &tn); err != nil {
		t.Fatal(err)
	}
	testutil.Eventually(t, timeout, func() bool {
		_, _, err := getKeyAccess(env.Client, "tenant-acme")
		return apierrors.IsNotFound(err)
	})
	var other rbacv1.Role
	if err := env.Client.Get(ctx, client.ObjectKey{Namespace: "tenant-acme", Name: "somebody-elses"}, &other); err != nil {
		t.Errorf("a Role the Tenant does not control was removed: %v", err)
	}
}

func ptrTrue() *bool { b := true; return &b }

// A tenant that already exists gets the Role and the RoleBinding back when
// they are removed by hand, and a Role whose rules were widened is corrected.
func TestTenantRestoresTheAPIAccount(t *testing.T) {
	env := testutil.Start(t, withAPIAccount(apiAccount))
	ctx := context.Background()
	create(t, env.Client, newTenant("acme", "0", "m1"))
	waitReady(t, env.Client, "acme")
	testutil.Eventually(t, timeout, func() bool { _, _, err := getKeyAccess(env.Client, "tenant-acme"); return err == nil })

	role, rb, _ := getKeyAccess(env.Client, "tenant-acme")
	if err := env.Client.Delete(ctx, role); err != nil {
		t.Fatal(err)
	}
	if err := env.Client.Delete(ctx, rb); err != nil {
		t.Fatal(err)
	}
	testutil.Eventually(t, timeout, func() bool { _, _, err := getKeyAccess(env.Client, "tenant-acme"); return err == nil })

	role, _, _ = getKeyAccess(env.Client, "tenant-acme")
	role.Rules = append(role.Rules, rbacv1.PolicyRule{APIGroups: []string{""}, Resources: []string{"configmaps"}, Verbs: []string{"*"}})
	if err := env.Client.Update(ctx, role); err != nil {
		t.Fatal(err)
	}
	testutil.Eventually(t, timeout, func() bool {
		r, _, err := getKeyAccess(env.Client, "tenant-acme")
		return err == nil && len(r.Rules) == 1
	})
}

func TestTenantDeleteRemovesTheAPIAccount(t *testing.T) {
	env := testutil.Start(t, withAPIAccount(apiAccount))
	ctx := context.Background()
	create(t, env.Client, newTenant("acme", "0", "m1"))
	waitReady(t, env.Client, "acme")
	testutil.Eventually(t, timeout, func() bool { _, _, err := getKeyAccess(env.Client, "tenant-acme"); return err == nil })
	var tn v1alpha1.Tenant
	if err := env.Client.Get(ctx, client.ObjectKey{Name: "acme"}, &tn); err != nil {
		t.Fatal(err)
	}
	if err := env.Client.Delete(ctx, &tn); err != nil {
		t.Fatal(err)
	}
	testutil.Eventually(t, timeout, func() bool {
		err := env.Client.Get(ctx, client.ObjectKey{Name: "acme"}, &v1alpha1.Tenant{})
		return apierrors.IsNotFound(err)
	})
	// envtest runs no namespace controller: the namespace stays Terminating
	// with its content, so the operator itself must have removed the access.
	if _, _, err := getKeyAccess(env.Client, "tenant-acme"); !apierrors.IsNotFound(err) {
		t.Errorf("after the deletion of the Tenant: Role/RoleBinding err = %v, want NotFound", err)
	}
}

func TestOperatorRefusesAMalformedAPIAccount(t *testing.T) {
	for _, v := range []string{"jazo-api", "/jazo-api", "jazo-console/", "a/b/c", "Jazo/api", "jazo-console/Jazo_API", " /x"} {
		if _, err := tenant.ParseServiceAccount(v); err == nil {
			t.Errorf("ParseServiceAccount(%q) accepted", v)
		}
	}
	// With every dependency present, the refusal is the one of the flag.
	_, err := operator.NewManager(nil, operator.Options{APIServiceAccount: "bad", LiteLLM: testutil.NewFakeLiteLLM(),
		Keycloak: testutil.NewFakeKeycloak(), Prometheus: testutil.NewFakePrometheus()})
	if err == nil || !strings.Contains(err.Error(), "--api-service-account") {
		t.Errorf("NewManager with a malformed api service account: err = %v, want a refusal naming --api-service-account", err)
	}
	if sa, err := tenant.ParseServiceAccount(apiAccount); err != nil || sa.Namespace != "jazo-console" || sa.Name != "jazo-api" {
		t.Errorf("ParseServiceAccount(%q) = %+v, %v", apiAccount, sa, err)
	}
	if sa, err := tenant.ParseServiceAccount(""); err != nil || sa != nil {
		t.Errorf("empty flag = %+v, %v; want nil, nil", sa, err)
	}
}
