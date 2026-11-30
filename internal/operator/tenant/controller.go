// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// Package tenant reconciles the Tenant resource: the tenant namespace and its
// guardrails, the optional KAI queue, the LiteLLM team and the Keycloak group.
package tenant

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"jazo.ai/platform/api/v1alpha1"
	"jazo.ai/platform/internal/keycloak"
	"jazo.ai/platform/internal/litellm"
	"jazo.ai/platform/internal/operator/common"
	"jazo.ai/platform/internal/operator/metrics"
	"jazo.ai/platform/internal/product"
	"jazo.ai/platform/internal/promql"
)

const (
	// Finalizer holds a deleted Tenant until its workloads, team and group are gone and the
	// deletion of its namespace has been requested (the namespace may still be terminating).
	Finalizer = "jazo.ai/tenant"
	// DefaultRetryAfter is the requeue delay while LiteLLM or Keycloak is unavailable.
	DefaultRetryAfter = 30 * time.Second
	// PromptStorageMessage is the message of the PromptStorage condition and
	// of its warning event: spec.storePrompts has no effect (decision D16).
	PromptStorageMessage = "L'enregistrement des prompts n'est pas disponible dans cette version : seules les métadonnées des appels sont journalisées."
)

// Reconciler reconciles Tenant objects.
type Reconciler struct {
	Client   client.Client
	LiteLLM  litellm.AdminAPI
	Keycloak keycloak.AdminAPI
	// HasKAI reports whether the KAI Queue API is served; it is called on every reconcile.
	HasKAI func() bool
	// Prometheus serves the token usage of the monthly quota.
	Prometheus promql.API
	// Clock returns the current time; nil means time.Now.
	Clock func() time.Time
	// QuotaInterval is how often the quota of a Ready tenant is evaluated;
	// zero means DefaultQuotaInterval.
	QuotaInterval time.Duration
	// Recorder emits the Kubernetes events of the Tenant.
	Recorder events.EventRecorder
	// RetryAfter is the requeue delay while a service is unavailable or the
	// tenant workloads are still being deleted; zero means DefaultRetryAfter.
	RetryAfter time.Duration
	// APIServiceAccount is the ServiceAccount of jazo-api: it gets, in each
	// tenant namespace, the Role APIKeysAccess (get on Secrets) to read the
	// value of a key it has just created. Nil: nothing is granted, and what a
	// previous run granted is removed.
	APIServiceAccount *ServiceAccountRef
}

// SetupWithManager registers r with mgr: it watches Tenants, the namespaced
// objects they own, and the deletion of their ApiKeys and ModelDeployments, so
// a finalizing tenant proceeds as soon as its last one is gone.
func (r *Reconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		Named("tenant").
		For(&v1alpha1.Tenant{}).
		Owns(&corev1.Namespace{}).
		Owns(&corev1.ResourceQuota{}).
		Owns(&networkingv1.NetworkPolicy{}).
		Owns(&rbacv1.Role{}).
		Owns(&rbacv1.RoleBinding{}).
		Watches(&v1alpha1.ApiKey{}, handler.EnqueueRequestsFromMapFunc(r.tenantOfObject),
			builder.WithPredicates(deletedOnly)).
		Watches(&v1alpha1.ModelDeployment{}, handler.EnqueueRequestsFromMapFunc(r.tenantOfObject),
			builder.WithPredicates(deletedOnly)).
		Complete(r)
}

// deletedOnly passes the delete events only.
var deletedOnly = predicate.Funcs{
	CreateFunc:  func(event.CreateEvent) bool { return false },
	UpdateFunc:  func(event.UpdateEvent) bool { return false },
	GenericFunc: func(event.GenericEvent) bool { return false },
}

// tenantOfObject maps a namespaced object to the Tenant named by the
// jazo.ai/tenant label of its namespace, or by the namespace name without its
// "tenant-" prefix when the namespace cannot be read.
func (r *Reconciler) tenantOfObject(ctx context.Context, obj client.Object) []reconcile.Request {
	name := strings.TrimPrefix(obj.GetNamespace(), "tenant-")
	var ns corev1.Namespace
	if err := r.Client.Get(ctx, client.ObjectKey{Name: obj.GetNamespace()}, &ns); err == nil {
		name = ns.Labels[common.LabelTenant]
	}
	if name == "" {
		return nil
	}
	return []reconcile.Request{{NamespacedName: client.ObjectKey{Name: name}}}
}

// Reconcile implements reconcile.Reconciler.
func (r *Reconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var tn v1alpha1.Tenant
	if err := r.Client.Get(ctx, req.NamespacedName, &tn); err != nil {
		if apierrors.IsNotFound(err) {
			metrics.DeleteTenant(req.Name)
		}
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !tn.DeletionTimestamp.IsZero() {
		return r.finalize(ctx, &tn)
	}
	if tn.Name == product.ReservedTenantName {
		return r.reservedName(ctx, &tn)
	}
	if controllerutil.AddFinalizer(&tn, Finalizer) {
		if err := r.Client.Update(ctx, &tn); err != nil {
			return ctrl.Result{}, fmt.Errorf("add finalizer: %w", err)
		}
	}
	before := tn.Status.DeepCopy()
	setPromptStorage(&tn)

	if err := r.applyChildren(ctx, &tn); err != nil {
		return ctrl.Result{}, err
	}
	tn.Status.Namespace = common.TenantNamespace(tn.Name)

	if err := r.ensureTeam(ctx, &tn); err != nil {
		if litellm.IsUnavailable(err) {
			return r.unavailable(ctx, &tn, before, v1alpha1.ReasonLiteLLMUnavailable, err)
		}
		return ctrl.Result{}, fmt.Errorf("reconcile LiteLLM team: %w", err)
	}
	// The quota runs before the Keycloak group: a Keycloak outage must not
	// suspend the token quota.
	quotaBefore := quotaStatus(&tn)
	if err := r.enforceQuota(ctx, &tn); err != nil {
		if litellm.IsUnavailable(err) {
			return r.unavailable(ctx, &tn, before, v1alpha1.ReasonLiteLLMUnavailable, err)
		}
		return ctrl.Result{}, fmt.Errorf("enforce token quota: %w", err)
	}
	if err := r.ensureGroups(ctx, tn.Name); err != nil {
		r.quotaEvents(&tn, quotaBefore)
		if keycloak.IsUnavailable(err) {
			return r.unavailable(ctx, &tn, before, v1alpha1.ReasonKeycloakUnavailable, err)
		}
		if uerr := r.updateStatus(ctx, &tn, before); uerr != nil {
			return ctrl.Result{}, uerr
		}
		return ctrl.Result{}, fmt.Errorf("reconcile Keycloak group: %w", err)
	}

	changed := meta.SetStatusCondition(&tn.Status.Conditions, metav1.Condition{
		Type:               v1alpha1.ConditionReady,
		Status:             metav1.ConditionTrue,
		Reason:             v1alpha1.ReasonReconciled,
		Message:            "namespace, guardrails, LiteLLM team and Keycloak group are in place",
		ObservedGeneration: tn.Generation,
	})
	if err := r.updateStatus(ctx, &tn, before); err != nil {
		return ctrl.Result{}, err
	}
	if changed {
		r.Recorder.Eventf(&tn, nil, corev1.EventTypeNormal, v1alpha1.ReasonReconciled, "Reconcile",
			"tenant reconciled in namespace %s", tn.Status.Namespace)
	}
	r.quotaEvents(&tn, quotaBefore)
	return ctrl.Result{RequeueAfter: r.quotaInterval()}, nil
}

// ensureGroups creates the Keycloak group of the tenant and its two role
// subgroups (administrators, viewers). Deleting the group deletes its subgroups.
func (r *Reconciler) ensureGroups(ctx context.Context, name string) error {
	for _, path := range []string{GroupPath(name), AdminGroupPath(name), ViewerGroupPath(name)} {
		if _, err := r.Keycloak.EnsureGroup(ctx, path); err != nil {
			return err
		}
	}
	return nil
}

// reservedName reports that the name of tn is reserved: Ready is False and no
// finalizer, namespace, team or group is created for it.
func (r *Reconciler) reservedName(ctx context.Context, tn *v1alpha1.Tenant) (ctrl.Result, error) {
	before := tn.Status.DeepCopy()
	changed := meta.SetStatusCondition(&tn.Status.Conditions, metav1.Condition{
		Type:               v1alpha1.ConditionReady,
		Status:             metav1.ConditionFalse,
		Reason:             v1alpha1.ReasonReservedName,
		Message:            "Le nom « " + tn.Name + " » est réservé aux administrateurs de la plateforme ; choisissez un autre nom de locataire.",
		ObservedGeneration: tn.Generation,
	})
	if err := r.updateStatus(ctx, tn, before); err != nil {
		return ctrl.Result{}, err
	}
	if changed {
		r.Recorder.Eventf(tn, nil, corev1.EventTypeWarning, v1alpha1.ReasonReservedName, "Reconcile", "tenant name %s is reserved", tn.Name)
	}
	return ctrl.Result{}, nil
}

// quotaEvents emits the block and unblock events of tn, whose QuotaExceeded
// condition had status quotaBefore. Events only on True<->False: entering or
// leaving Unknown (a Prometheus outage) does not change the block state, so it
// is not announced.
func (r *Reconciler) quotaEvents(tn *v1alpha1.Tenant, quotaBefore metav1.ConditionStatus) {
	switch quotaAfter := quotaStatus(tn); {
	case (quotaBefore == metav1.ConditionFalse || quotaBefore == "") && quotaAfter == metav1.ConditionTrue:
		r.Recorder.Eventf(tn, nil, corev1.EventTypeWarning, v1alpha1.ReasonQuotaExceeded, "Quota",
			"monthly token quota reached (%d/%d), team blocked", tn.Status.Usage.Tokens, tn.Spec.TokenQuotaPerMonth)
	case quotaBefore == metav1.ConditionTrue && quotaAfter == metav1.ConditionFalse:
		r.Recorder.Eventf(tn, nil, corev1.EventTypeNormal, v1alpha1.ReasonReconciled, "Quota", "monthly token quota no longer reached, team unblocked")
	}
}

// enforceQuota evaluates the monthly token usage and blocks or unblocks the
// LiteLLM team accordingly. A Prometheus outage is advisory: the block state
// is left alone and the QuotaExceeded condition turns Unknown.
func (r *Reconciler) enforceQuota(ctx context.Context, tn *v1alpha1.Tenant) error {
	now := time.Now()
	if r.Clock != nil {
		now = r.Clock()
	}
	usage, err := Evaluate(ctx, r.Prometheus, now, tn.Name)
	if err != nil {
		if promql.IsUnavailable(err) {
			logf.FromContext(ctx).Info("Prometheus unavailable, quota block state unchanged", "error", err.Error())
			quotaUnknown(tn)
			return nil
		}
		return err
	}
	_, err = Apply(ctx, r.LiteLLM, tn, usage)
	return err
}

// applyChildren server-side applies the namespace, the GPU quota, the network
// policies and, when KAI is installed, the queue of tn.
func (r *Reconciler) applyChildren(ctx context.Context, tn *v1alpha1.Tenant) error {
	if err := r.apply(ctx, namespace(tn)); err != nil {
		return fmt.Errorf("apply namespace: %w", err)
	}
	if tn.Spec.GPUQuota.Sign() > 0 {
		if err := r.apply(ctx, gpuQuota(tn)); err != nil {
			return fmt.Errorf("apply resource quota: %w", err)
		}
	} else if err := r.deleteGPUQuota(ctx, tn); err != nil {
		return err
	}
	for _, np := range networkPolicies(tn) {
		if err := r.apply(ctx, np); err != nil {
			return fmt.Errorf("apply network policy %s: %w", *np.Name, err)
		}
	}
	if err := r.applyAPIAccess(ctx, tn); err != nil {
		return err
	}
	if r.HasKAI() {
		if err := r.apply(ctx, client.ApplyConfigurationFromUnstructured(queue(tn))); err != nil {
			return fmt.Errorf("apply KAI queue: %w", err)
		}
	}
	return nil
}

// applyAPIAccess applies the Role and RoleBinding APIKeysAccess of tn, or
// deletes the ones tn controls when no ServiceAccount is configured.
func (r *Reconciler) applyAPIAccess(ctx context.Context, tn *v1alpha1.Tenant) error {
	if r.APIServiceAccount != nil {
		if err := r.apply(ctx, apiKeysRole(tn)); err != nil {
			return fmt.Errorf("apply Role %s: %w", APIKeysAccess, err)
		}
		if err := r.apply(ctx, apiKeysRoleBinding(tn, *r.APIServiceAccount)); err != nil {
			return fmt.Errorf("apply RoleBinding %s: %w", APIKeysAccess, err)
		}
		return nil
	}
	return r.deleteAPIAccess(ctx, tn)
}

// deleteAPIAccess deletes the Role and RoleBinding APIKeysAccess of tn, only
// when tn controls them (an object of that name made by somebody else stays).
func (r *Reconciler) deleteAPIAccess(ctx context.Context, tn *v1alpha1.Tenant) error {
	key := client.ObjectKey{Namespace: common.TenantNamespace(tn.Name), Name: APIKeysAccess}
	for _, obj := range []client.Object{&rbacv1.RoleBinding{}, &rbacv1.Role{}} {
		if err := r.Client.Get(ctx, key, obj); err != nil {
			if apierrors.IsNotFound(err) {
				continue
			}
			return fmt.Errorf("get %T %s: %w", obj, APIKeysAccess, err)
		}
		if ref := metav1.GetControllerOf(obj); ref == nil || ref.UID != tn.UID {
			continue
		}
		if err := r.Client.Delete(ctx, obj); client.IgnoreNotFound(err) != nil {
			return fmt.Errorf("delete %T %s: %w", obj, APIKeysAccess, err)
		}
	}
	return nil
}

func (r *Reconciler) apply(ctx context.Context, ac runtime.ApplyConfiguration) error {
	return r.Client.Apply(ctx, ac, client.FieldOwner(common.FieldManager), client.ForceOwnership)
}

// deleteGPUQuota removes the GPU quota of a tenant whose quota dropped to zero.
func (r *Reconciler) deleteGPUQuota(ctx context.Context, tn *v1alpha1.Tenant) error {
	var rq corev1.ResourceQuota
	err := r.Client.Get(ctx, client.ObjectKey{Namespace: common.TenantNamespace(tn.Name), Name: GPUQuotaName}, &rq)
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("get resource quota: %w", err)
	}
	if err := r.Client.Delete(ctx, &rq); client.IgnoreNotFound(err) != nil {
		return fmt.Errorf("delete resource quota: %w", err)
	}
	return nil
}

// ensureTeam creates or updates the LiteLLM team of tn when it differs from
// the spec. It keeps the current Blocked flag: the quota evaluation owns it.
func (r *Reconciler) ensureTeam(ctx context.Context, tn *v1alpha1.Tenant) error {
	cur, err := r.LiteLLM.TeamInfo(ctx, tn.Name)
	exists := err == nil
	if err != nil && !litellm.IsNotFound(err) {
		return err
	}
	want := litellm.Team{ID: tn.Name, Alias: displayName(tn), Models: tn.Spec.AllowedModels, Blocked: exists && cur.Blocked}
	// The model list is a set: compare sorted copies so a reordering is not an update.
	if exists && cur.Alias == want.Alias && slices.Equal(sortedCopy(cur.Models), sortedCopy(want.Models)) {
		return nil
	}
	return r.LiteLLM.UpsertTeam(ctx, want)
}

func sortedCopy(s []string) []string {
	c := slices.Clone(s)
	slices.Sort(c)
	return c
}

// finalize revokes everything the tenant holds, in order: its ApiKey and
// ModelDeployment objects (whose own finalizers revoke the keys and models in
// LiteLLM), then the LiteLLM team, the Keycloak group, the KAI queue and the
// namespace. The finalizer is removed once all of them succeeded and the
// namespace deletion has been requested; the namespace may still be terminating.
func (r *Reconciler) finalize(ctx context.Context, tn *v1alpha1.Tenant) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(tn, Finalizer) {
		metrics.DeleteTenant(tn.Name)
		return ctrl.Result{}, nil
	}
	log := logf.FromContext(ctx)
	before := tn.Status.DeepCopy()
	ns := common.TenantNamespace(tn.Name)

	remaining, err := r.deleteWorkloads(ctx, ns)
	if err != nil {
		return ctrl.Result{}, err
	}
	if remaining > 0 {
		log.Info("waiting for the tenant workloads to be deleted", "namespace", ns, "remaining", remaining)
		return ctrl.Result{RequeueAfter: r.retryAfter()}, nil
	}

	if err := r.LiteLLM.DeleteTeam(ctx, tn.Name); err != nil {
		if litellm.IsUnavailable(err) {
			return r.unavailable(ctx, tn, before, v1alpha1.ReasonLiteLLMUnavailable, err)
		}
		return ctrl.Result{}, fmt.Errorf("delete LiteLLM team: %w", err)
	}
	if err := r.Keycloak.DeleteGroup(ctx, GroupPath(tn.Name)); err != nil {
		if keycloak.IsUnavailable(err) {
			return r.unavailable(ctx, tn, before, v1alpha1.ReasonKeycloakUnavailable, err)
		}
		return ctrl.Result{}, fmt.Errorf("delete Keycloak group: %w", err)
	}
	if r.HasKAI() {
		q := queue(tn)
		if err := r.Client.Delete(ctx, q); client.IgnoreNotFound(err) != nil && !meta.IsNoMatchError(err) {
			return ctrl.Result{}, fmt.Errorf("delete KAI queue: %w", err)
		}
	}
	// The API loses its access first; the namespace deletion that follows
	// would remove them anyway, but may last.
	if err := r.deleteAPIAccess(ctx, tn); err != nil {
		return ctrl.Result{}, err
	}
	nsObj := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}
	if err := r.Client.Delete(ctx, nsObj); client.IgnoreNotFound(err) != nil {
		return ctrl.Result{}, fmt.Errorf("delete namespace: %w", err)
	}

	controllerutil.RemoveFinalizer(tn, Finalizer)
	// NotFound: a pass on a stale cached copy after the finalizer was already removed.
	if err := r.Client.Update(ctx, tn); client.IgnoreNotFound(err) != nil {
		return ctrl.Result{}, fmt.Errorf("remove finalizer: %w", err)
	}
	metrics.DeleteTenant(tn.Name)
	return ctrl.Result{}, nil
}

// deleteWorkloads deletes the ApiKey and ModelDeployment objects of namespace
// ns and returns how many still exist.
func (r *Reconciler) deleteWorkloads(ctx context.Context, ns string) (int, error) {
	var keys v1alpha1.ApiKeyList
	if err := r.Client.List(ctx, &keys, client.InNamespace(ns)); err != nil {
		return 0, fmt.Errorf("list ApiKeys: %w", err)
	}
	var models v1alpha1.ModelDeploymentList
	if err := r.Client.List(ctx, &models, client.InNamespace(ns)); err != nil {
		return 0, fmt.Errorf("list ModelDeployments: %w", err)
	}
	objs := make([]client.Object, 0, len(keys.Items)+len(models.Items))
	for i := range keys.Items {
		objs = append(objs, &keys.Items[i])
	}
	for i := range models.Items {
		objs = append(objs, &models.Items[i])
	}
	for _, o := range objs {
		if !o.GetDeletionTimestamp().IsZero() {
			continue
		}
		if err := r.Client.Delete(ctx, o); client.IgnoreNotFound(err) != nil {
			return 0, fmt.Errorf("delete %T %s/%s: %w", o, ns, o.GetName(), err)
		}
	}
	return len(objs), nil
}

// unavailable records that a service the tenant depends on is down: Ready
// turns False with reason, a warning event is emitted on the transition, and
// the reconcile is retried after RetryAfter rather than with the error
// backoff, so an outage does not hot-loop.
func (r *Reconciler) unavailable(ctx context.Context, tn *v1alpha1.Tenant, before *v1alpha1.TenantStatus, reason string, cause error) (ctrl.Result, error) {
	service := "LiteLLM"
	if reason == v1alpha1.ReasonKeycloakUnavailable {
		service = "Keycloak"
	}
	changed := meta.SetStatusCondition(&tn.Status.Conditions, metav1.Condition{
		Type:               v1alpha1.ConditionReady,
		Status:             metav1.ConditionFalse,
		Reason:             reason,
		Message:            service + " admin API unavailable; retrying",
		ObservedGeneration: tn.Generation,
	})
	if err := r.updateStatus(ctx, tn, before); err != nil {
		return ctrl.Result{}, err
	}
	if changed {
		r.Recorder.Eventf(tn, nil, corev1.EventTypeWarning, reason, "Reconcile", "%s unavailable: %v", service, cause)
	}
	logf.FromContext(ctx).Info("service unavailable, retrying", "service", service, "error", cause.Error(), "retryAfter", r.retryAfter())
	return ctrl.Result{RequeueAfter: r.retryAfter()}, nil
}

// updateStatus writes the status of tn through the status subresource when it
// differs from before, warns when the PromptStorage condition got a new
// generation, then publishes the metrics of tn as written. A tenant being
// deleted keeps its series until the finalizer is removed.
func (r *Reconciler) updateStatus(ctx context.Context, tn *v1alpha1.Tenant, before *v1alpha1.TenantStatus) error {
	if !equality.Semantic.DeepEqual(*before, tn.Status) {
		if err := r.Client.Status().Update(ctx, tn); err != nil {
			return fmt.Errorf("update status: %w", err)
		}
		r.promptStorageEvent(tn, before)
	}
	if tn.DeletionTimestamp.IsZero() {
		metrics.SetTenant(tn)
	}
	return nil
}

// setPromptStorage reports that spec.storePrompts has no effect: the
// PromptStorage condition is False/NotImplemented while the field is true,
// and removed otherwise. The tenant stays Ready.
func setPromptStorage(tn *v1alpha1.Tenant) {
	if !tn.Spec.StorePrompts {
		meta.RemoveStatusCondition(&tn.Status.Conditions, v1alpha1.ConditionPromptStorage)
		return
	}
	meta.SetStatusCondition(&tn.Status.Conditions, metav1.Condition{
		Type:               v1alpha1.ConditionPromptStorage,
		Status:             metav1.ConditionFalse,
		Reason:             v1alpha1.ReasonNotImplemented,
		Message:            PromptStorageMessage,
		ObservedGeneration: tn.Generation,
	})
}

// promptStorageEvent emits the warning of the PromptStorage condition once per
// generation of tn: when the written condition is new, or observes another
// generation than the one in before (the status read at the start of the
// reconcile, so a requeue does not repeat it).
func (r *Reconciler) promptStorageEvent(tn *v1alpha1.Tenant, before *v1alpha1.TenantStatus) {
	c := meta.FindStatusCondition(tn.Status.Conditions, v1alpha1.ConditionPromptStorage)
	if c == nil {
		return
	}
	if old := meta.FindStatusCondition(before.Conditions, v1alpha1.ConditionPromptStorage); old != nil && old.ObservedGeneration == c.ObservedGeneration {
		return
	}
	r.Recorder.Eventf(tn, nil, corev1.EventTypeWarning, v1alpha1.ReasonNotImplemented, "Reconcile", "%s", c.Message)
}

// quotaStatus returns the status of the QuotaExceeded condition, empty when unset.
func quotaStatus(tn *v1alpha1.Tenant) metav1.ConditionStatus {
	if c := meta.FindStatusCondition(tn.Status.Conditions, v1alpha1.ConditionQuotaExceeded); c != nil {
		return c.Status
	}
	return ""
}

func (r *Reconciler) quotaInterval() time.Duration {
	if r.QuotaInterval > 0 {
		return r.QuotaInterval
	}
	return DefaultQuotaInterval
}

func (r *Reconciler) retryAfter() time.Duration {
	if r.RetryAfter > 0 {
		return r.RetryAfter
	}
	return DefaultRetryAfter
}
