// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// Package apikey reconciles the ApiKey resource: a LiteLLM virtual key of the
// tenant team, restricted to models the tenant allows, whose secret is kept in
// a Secret of the ApiKey namespace and copied to the Secrets of spec.exportTo.
package apikey

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"jazo.ai/platform/api/v1alpha1"
	"jazo.ai/platform/internal/litellm"
	"jazo.ai/platform/internal/operator/common"
)

const (
	// Finalizer holds a deleted ApiKey until its LiteLLM key is revoked.
	Finalizer = "jazo.ai/apikey"
	// DefaultRetryAfter is the requeue delay while LiteLLM is unavailable or
	// the key cannot be issued yet (no tenant, model not allowed).
	DefaultRetryAfter = 30 * time.Second
	// maxExpiryRequeue caps the wait before a Ready key with an expiry is
	// reconciled again to report Expired.
	maxExpiryRequeue = 24 * time.Hour
)

// errSecretConflict reports a Secret of the expected name that the ApiKey does not control.
var errSecretConflict = errors.New("secret exists and is not controlled by the ApiKey")

// Reconciler reconciles ApiKey objects.
type Reconciler struct {
	Client client.Client
	// APIReader reads the Secret from the API server rather than the cache, so
	// a Secret just written is never mistaken for a missing one (which would
	// revoke and reissue the key); nil means Client.
	APIReader client.Reader
	LiteLLM   litellm.AdminAPI
	// Recorder emits the Kubernetes events of the ApiKey.
	Recorder events.EventRecorder
	// Clock returns the current time; nil means time.Now.
	Clock func() time.Time
	// RetryAfter is the requeue delay while LiteLLM is unavailable or the key
	// cannot be issued yet; zero means DefaultRetryAfter.
	RetryAfter time.Duration
}

// SetupWithManager registers r with mgr: it watches ApiKeys, their Secrets
// and the exported copies of their Secrets.
func (r *Reconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		Named("apikey").
		For(&v1alpha1.ApiKey{}).
		Owns(&corev1.Secret{}).
		// Copies live in other namespaces, without owner reference: they are
		// mapped back to their ApiKey by label, so a deleted copy is restored.
		Watches(&corev1.Secret{}, handler.EnqueueRequestsFromMapFunc(keyOfCopy),
			builder.WithPredicates(predicate.NewPredicateFuncs(isCopy))).
		// A key without spec.models inherits the tenant allowed models: a
		// Tenant spec change must reach its keys promptly, not at the next
		// resync. Status writes (quota usage, every minute) and metadata
		// changes keep the generation and must not fan out KeyInfo calls.
		Watches(&v1alpha1.Tenant{}, handler.EnqueueRequestsFromMapFunc(r.keysOfTenant),
			builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Complete(r)
}

// keysOfTenant maps a Tenant to the ApiKeys of the namespaces carrying its
// jazo.ai/tenant label (tenant-<name>).
func (r *Reconciler) keysOfTenant(ctx context.Context, obj client.Object) []reconcile.Request {
	var nss corev1.NamespaceList
	if err := r.Client.List(ctx, &nss, client.MatchingLabels{common.LabelTenant: obj.GetName()}); err != nil {
		logf.FromContext(ctx).Error(err, "list the namespaces of tenant", "tenant", obj.GetName())
		return nil
	}
	var reqs []reconcile.Request
	for _, ns := range nss.Items {
		var keys v1alpha1.ApiKeyList
		if err := r.Client.List(ctx, &keys, client.InNamespace(ns.Name)); err != nil {
			logf.FromContext(ctx).Error(err, "list the ApiKeys of namespace", "namespace", ns.Name)
			continue
		}
		for _, k := range keys.Items {
			reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&k)})
		}
	}
	return reqs
}

// Reconcile implements reconcile.Reconciler. In order: resolve the tenant,
// check the models and the expiry, validate or issue the LiteLLM key, write
// the Secret, sync its exported copies, then the status.
func (r *Reconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var ak v1alpha1.ApiKey
	if err := r.Client.Get(ctx, req.NamespacedName, &ak); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !ak.DeletionTimestamp.IsZero() {
		return r.finalize(ctx, &ak)
	}
	if controllerutil.AddFinalizer(&ak, Finalizer) {
		if err := r.Client.Update(ctx, &ak); err != nil {
			return ctrl.Result{}, fmt.Errorf("add finalizer: %w", err)
		}
	}
	before := ak.Status.DeepCopy()

	tn, why, err := r.tenantOf(ctx, &ak)
	if err != nil {
		return ctrl.Result{}, err
	}
	if tn == nil {
		return r.refuse(ctx, &ak, before, v1alpha1.ReasonNoTenant, why, true)
	}
	models, refused := effectiveModels(&ak, tn)
	if msg := modelsMessage(tn.Name, models, refused); msg != "" {
		return r.refuseAndRevoke(ctx, &ak, before, v1alpha1.ReasonModelNotAllowed, msg, true)
	}
	var expiresAt *time.Time
	if ak.Spec.ExpiresAt != nil {
		expiresAt = &ak.Spec.ExpiresAt.Time
	}
	duration, expired := keyDuration(expiresAt, r.now())
	if expired {
		return r.refuseAndRevoke(ctx, &ak, before, v1alpha1.ReasonExpired,
			"expiresAt "+ak.Spec.ExpiresAt.UTC().Format(time.RFC3339)+" is past", false)
	}

	kr := litellm.KeyRequest{TeamID: tn.Name, Alias: Alias(ak.Namespace, ak.Name), Models: models, Duration: duration}
	value, err := r.ensureKey(ctx, &ak, kr)
	if err != nil {
		switch {
		case litellm.IsUnavailable(err):
			return r.unavailable(ctx, &ak, before, err)
		case errors.Is(err, errSecretConflict):
			return r.refuse(ctx, &ak, before, v1alpha1.ReasonSecretConflict,
				"Secret "+SecretName(ak.Name)+" exists and is not controlled by this ApiKey", true)
		}
		// Any other failure: Ready must not keep claiming a key that may be
		// dead. The error is returned for the manager backoff.
		if r.setReady(&ak, metav1.ConditionFalse, v1alpha1.ReasonKeyIssueFailed,
			"the LiteLLM key could not be validated, issued or written to the Secret; retrying") {
			r.Recorder.Eventf(&ak, nil, corev1.EventTypeWarning, v1alpha1.ReasonKeyIssueFailed, "Reconcile",
				"LiteLLM key %s could not be issued; retrying", kr.Alias)
		}
		if uerr := r.updateStatus(ctx, &ak, before); uerr != nil {
			return ctrl.Result{}, errors.Join(err, uerr)
		}
		return ctrl.Result{}, err
	}

	ak.Status.SecretRef = &corev1.LocalObjectReference{Name: SecretName(ak.Name)}
	ak.Status.KeyAlias = kr.Alias
	base := "LiteLLM key " + kr.Alias + " is in Secret " + SecretName(ak.Name)
	res, err := r.export(ctx, &ak, before, value, base)
	if err != nil {
		return ctrl.Result{}, err
	}
	if res != nil {
		return expiryRequeue(res, expiresAt, r.now()), nil
	}
	changed := r.setReady(&ak, metav1.ConditionTrue, v1alpha1.ReasonReconciled, base+exportedNote(&ak))
	if err := r.updateStatus(ctx, &ak, before); err != nil {
		return ctrl.Result{}, err
	}
	if changed {
		r.Recorder.Eventf(&ak, nil, corev1.EventTypeNormal, v1alpha1.ReasonReconciled, "Reconcile",
			"LiteLLM key %s issued to tenant %s in Secret %s", kr.Alias, tn.Name, SecretName(ak.Name))
	}
	return expiryRequeue(&ctrl.Result{}, expiresAt, r.now()), nil
}

// export syncs the copies of the Secret of ak holding value. It returns nil
// when every copy is in place; otherwise the result of the reconcile, after
// Ready turned False with ExportConflict, ExportNamespaceMissing (both
// retried after RetryAfter) or ExportFailed (error backoff). The key itself
// stays issued and the status references set.
func (r *Reconciler) export(ctx context.Context, ak *v1alpha1.ApiKey, before *v1alpha1.ApiKeyStatus, value, base string) (*ctrl.Result, error) {
	probs, err := r.syncExports(ctx, ak, value)
	if err != nil {
		msg := base + "; the Secret could not be exported; retrying"
		if errors.Is(err, errExportLabel) {
			// Only a spec change can lift this: no retry.
			msg = base + "; it cannot be exported: " + copyLabel(ak) + " is longer than 63 characters (label value)"
			res, rerr := r.refuse(ctx, ak, before, v1alpha1.ReasonExportFailed, msg, false)
			return &res, rerr
		}
		// The cause names objects and API statuses, never the key value.
		logf.FromContext(ctx).Error(err, "export the ApiKey Secret")
		if r.setReady(ak, metav1.ConditionFalse, v1alpha1.ReasonExportFailed, msg) {
			r.Recorder.Eventf(ak, nil, corev1.EventTypeWarning, v1alpha1.ReasonExportFailed, "Reconcile", "%s", msg)
		}
		if uerr := r.updateStatus(ctx, ak, before); uerr != nil {
			return &ctrl.Result{}, errors.Join(err, uerr)
		}
		return &ctrl.Result{}, err
	}
	if probs.empty() {
		return nil, nil
	}
	reason, msg := probs.reason(base)
	res, err := r.refuse(ctx, ak, before, reason, msg, true)
	return &res, err
}

// exportedNote lists the export targets of ak for the Ready message.
func exportedNote(ak *v1alpha1.ApiKey) string {
	if len(ak.Spec.ExportTo) == 0 {
		return ""
	}
	targets := make([]string, len(ak.Spec.ExportTo))
	for i, e := range ak.Spec.ExportTo {
		targets[i] = e.Namespace + "/" + e.Name
	}
	return ", exported to " + strings.Join(targets, ", ")
}

// expiryRequeue returns res, brought forward to the expiry of a key expiring
// at expiresAt (at most maxExpiryRequeue ahead) to report Expired and revoke it.
func expiryRequeue(res *ctrl.Result, expiresAt *time.Time, now time.Time) ctrl.Result {
	out := *res
	if expiresAt == nil {
		return out
	}
	at := min(expiresAt.Sub(now), maxExpiryRequeue)
	if out.RequeueAfter == 0 || at < out.RequeueAfter {
		out.RequeueAfter = at
	}
	return out
}

// tenantOf returns the Tenant named by the jazo.ai/tenant label of the
// namespace of ak, or nil and the reason when there is none.
func (r *Reconciler) tenantOf(ctx context.Context, ak *v1alpha1.ApiKey) (*v1alpha1.Tenant, string, error) {
	var ns corev1.Namespace
	if err := r.Client.Get(ctx, client.ObjectKey{Name: ak.Namespace}, &ns); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, "namespace " + ak.Namespace + " not found", nil
		}
		return nil, "", fmt.Errorf("get namespace: %w", err)
	}
	name := ns.Labels[common.LabelTenant]
	if name == "" {
		return nil, "namespace " + ak.Namespace + " has no " + common.LabelTenant + " label", nil
	}
	var tn v1alpha1.Tenant
	if err := r.Client.Get(ctx, client.ObjectKey{Name: name}, &tn); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, "tenant " + name + " of namespace " + ak.Namespace + " not found", nil
		}
		return nil, "", fmt.Errorf("get tenant: %w", err)
	}
	return &tn, "", nil
}

// ensureKey makes the Secret of ak hold a key LiteLLM knows under kr.Alias
// with the models of kr. A matching key is left alone; a key whose models
// differ (spec.models edited, or the tenant allowed models changed for a key
// inheriting them) is updated in place, so its secret never changes. The
// Secret is overwritten with a newly issued key only when LiteLLM no longer
// knows its key (or knows it under another alias). It returns the key value
// the Secret holds.
func (r *Reconciler) ensureKey(ctx context.Context, ak *v1alpha1.ApiKey, kr litellm.KeyRequest) (string, error) {
	key := client.ObjectKey{Namespace: ak.Namespace, Name: SecretName(ak.Name)}
	var sec corev1.Secret
	err := r.reader().Get(ctx, key, &sec)
	if apierrors.IsNotFound(err) {
		secret, err := r.issue(ctx, kr)
		if err != nil {
			return "", err
		}
		err = r.Client.Create(ctx, newSecret(ak, kr.TeamID, secret))
		if !apierrors.IsAlreadyExists(err) {
			if err != nil {
				return "", fmt.Errorf("create secret: %w", err)
			}
			return secret, nil
		}
		// The Secret appeared since the read. issue revoked every key of the
		// alias, so whatever it holds is dead: overwrite it.
		if err := r.reader().Get(ctx, key, &sec); err != nil {
			return "", fmt.Errorf("get secret: %w", err)
		}
		if !controlledBy(&sec, ak) {
			// Do not leave the key just issued behind a Secret we cannot write.
			if err := r.LiteLLM.DeleteKeyByAlias(ctx, kr.Alias); err != nil && !litellm.IsNotFound(err) {
				return "", fmt.Errorf("revoke LiteLLM key %s: %w", kr.Alias, err)
			}
			return "", errSecretConflict
		}
		if err := r.overwrite(ctx, &sec, ak, kr, secret); err != nil {
			return "", err
		}
		return secret, nil
	}
	if err != nil {
		return "", fmt.Errorf("get secret: %w", err)
	}
	if !controlledBy(&sec, ak) {
		return "", errSecretConflict
	}
	why := "LiteLLM does not know the key of the Secret"
	if current := string(sec.Data[SecretKey]); current != "" {
		info, err := r.LiteLLM.KeyInfo(ctx, current)
		if err != nil && !litellm.IsNotFound(err) {
			return "", fmt.Errorf("look up the key of secret %s: %w", key.Name, err)
		}
		switch {
		case err == nil && info.Alias == kr.Alias && sameSet(info.Models, kr.Models):
			return current, nil
		case err == nil && info.Alias == kr.Alias:
			err := r.LiteLLM.UpdateKeyModels(ctx, current, kr.Models)
			if err == nil {
				logf.FromContext(ctx).Info("LiteLLM key models updated in place", "alias", kr.Alias, "models", kr.Models)
				return current, nil
			}
			if !litellm.IsNotFound(err) {
				return "", fmt.Errorf("update the models of LiteLLM key %s: %w", kr.Alias, err)
			}
			// LiteLLM forgot the key between the lookup and the update: reissue.
		case err == nil:
			why = "the key of the Secret has another alias"
		}
	}
	logf.FromContext(ctx).Info(why+"; issuing a new key and overwriting the Secret",
		"secret", key.Name, "alias", kr.Alias)
	secret, err := r.issue(ctx, kr)
	if err != nil {
		return "", err
	}
	if err := r.overwrite(ctx, &sec, ak, kr, secret); err != nil {
		return "", err
	}
	return secret, nil
}

// issue revokes any key left under kr.Alias (a key issued earlier whose Secret
// was never written), then generates a new one and returns its secret.
func (r *Reconciler) issue(ctx context.Context, kr litellm.KeyRequest) (string, error) {
	if err := r.LiteLLM.DeleteKeyByAlias(ctx, kr.Alias); err != nil && !litellm.IsNotFound(err) {
		return "", fmt.Errorf("revoke stale LiteLLM key %s: %w", kr.Alias, err)
	}
	secret, err := r.LiteLLM.CreateKey(ctx, kr)
	if err != nil {
		return "", fmt.Errorf("generate LiteLLM key %s: %w", kr.Alias, err)
	}
	return secret, nil
}

// overwrite replaces the content of the existing Secret sec of ak with secret.
func (r *Reconciler) overwrite(ctx context.Context, sec *corev1.Secret, ak *v1alpha1.ApiKey, kr litellm.KeyRequest, secret string) error {
	if !controlledBy(sec, ak) {
		return errSecretConflict
	}
	fillSecret(sec, ak, kr.TeamID, secret)
	if err := r.Client.Update(ctx, sec); err != nil {
		return fmt.Errorf("update secret: %w", err)
	}
	return nil
}

// finalize revokes the LiteLLM key of ak, deletes its Secret (also garbage
// collected through the owner reference) and its exported copies, and removes
// the finalizer. The
// finalizer stays while the revocation fails.
func (r *Reconciler) finalize(ctx context.Context, ak *v1alpha1.ApiKey) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(ak, Finalizer) {
		return ctrl.Result{}, nil
	}
	before := ak.Status.DeepCopy()
	alias := Alias(ak.Namespace, ak.Name)
	if err := r.LiteLLM.DeleteKeyByAlias(ctx, alias); err != nil && !litellm.IsNotFound(err) {
		if litellm.IsUnavailable(err) {
			return r.unavailable(ctx, ak, before, err)
		}
		return ctrl.Result{}, fmt.Errorf("revoke LiteLLM key %s: %w", alias, err)
	}
	var sec corev1.Secret
	err := r.reader().Get(ctx, client.ObjectKey{Namespace: ak.Namespace, Name: SecretName(ak.Name)}, &sec)
	switch {
	case err == nil && controlledBy(&sec, ak):
		if err := r.Client.Delete(ctx, &sec); client.IgnoreNotFound(err) != nil {
			return ctrl.Result{}, fmt.Errorf("delete secret: %w", err)
		}
	case client.IgnoreNotFound(err) != nil:
		return ctrl.Result{}, fmt.Errorf("get secret: %w", err)
	}
	if err := r.deleteCopies(ctx, r.reader(), ak, nil); err != nil {
		return ctrl.Result{}, err
	}
	controllerutil.RemoveFinalizer(ak, Finalizer)
	// NotFound: a pass on a stale cached copy after the finalizer was already removed.
	if err := r.Client.Update(ctx, ak); client.IgnoreNotFound(err) != nil {
		return ctrl.Result{}, fmt.Errorf("remove finalizer: %w", err)
	}
	return ctrl.Result{}, nil
}

// refuseAndRevoke refuses like refuse, after revoking a key issued earlier:
// the alias in LiteLLM, the Secret ak controls and the status references.
// The message tells whether a key was revoked, and keeps saying so on later
// passes so the condition does not flap.
func (r *Reconciler) refuseAndRevoke(ctx context.Context, ak *v1alpha1.ApiKey, before *v1alpha1.ApiKeyStatus, reason, msg string, requeue bool) (ctrl.Result, error) {
	revoked, err := r.revokeIssued(ctx, ak)
	if err != nil {
		if litellm.IsUnavailable(err) {
			return r.unavailable(ctx, ak, before, err)
		}
		return ctrl.Result{}, err
	}
	const revokedNote = "; previously issued key revoked"
	cur := meta.FindStatusCondition(ak.Status.Conditions, v1alpha1.ConditionReady)
	switch {
	case revoked || (cur != nil && cur.Reason == reason && cur.Message == msg+revokedNote):
		msg += revokedNote
	default:
		msg += "; no key is issued"
	}
	return r.refuse(ctx, ak, before, reason, msg, requeue)
}

// revokeIssued deletes the exported copies of ak, revokes its key when one
// was issued (status references set, or a Secret ak controls exists) and
// reports whether it did. The status
// references are cleared only once the revocation succeeded.
func (r *Reconciler) revokeIssued(ctx context.Context, ak *v1alpha1.ApiKey) (bool, error) {
	var sec corev1.Secret
	err := r.reader().Get(ctx, client.ObjectKey{Namespace: ak.Namespace, Name: SecretName(ak.Name)}, &sec)
	if client.IgnoreNotFound(err) != nil {
		return false, fmt.Errorf("get secret: %w", err)
	}
	owned := err == nil && controlledBy(&sec, ak)
	// The copies go first and on every refused pass: a copy restored or left
	// behind must never outlive the refusal.
	if err := r.deleteCopies(ctx, r.reader(), ak, nil); err != nil {
		return false, err
	}
	if !owned && ak.Status.KeyAlias == "" && ak.Status.SecretRef == nil {
		return false, nil
	}
	alias := Alias(ak.Namespace, ak.Name)
	if err := r.LiteLLM.DeleteKeyByAlias(ctx, alias); err != nil && !litellm.IsNotFound(err) {
		return false, fmt.Errorf("revoke LiteLLM key %s: %w", alias, err)
	}
	if owned {
		if err := r.Client.Delete(ctx, &sec); client.IgnoreNotFound(err) != nil {
			return false, fmt.Errorf("delete secret: %w", err)
		}
	}
	ak.Status.SecretRef = nil
	ak.Status.KeyAlias = ""
	logf.FromContext(ctx).Info("previously issued key revoked", "alias", alias, "secret", SecretName(ak.Name))
	return true, nil
}

// refuse records why no key is issued: Ready turns False with reason and msg,
// and a warning event is emitted on the transition. requeue retries after
// RetryAfter, for causes another object may lift (tenant, models, Secret).
func (r *Reconciler) refuse(ctx context.Context, ak *v1alpha1.ApiKey, before *v1alpha1.ApiKeyStatus, reason, msg string, requeue bool) (ctrl.Result, error) {
	changed := r.setReady(ak, metav1.ConditionFalse, reason, msg)
	if err := r.updateStatus(ctx, ak, before); err != nil {
		return ctrl.Result{}, err
	}
	if changed {
		r.Recorder.Eventf(ak, nil, corev1.EventTypeWarning, reason, "Reconcile", "%s", msg)
	}
	if !requeue {
		return ctrl.Result{}, nil
	}
	return ctrl.Result{RequeueAfter: r.retryAfter()}, nil
}

// unavailable records that LiteLLM is down: Ready turns False, a warning event
// is emitted on the transition, and the reconcile is retried after RetryAfter
// rather than with the error backoff. Nothing else is changed.
func (r *Reconciler) unavailable(ctx context.Context, ak *v1alpha1.ApiKey, before *v1alpha1.ApiKeyStatus, cause error) (ctrl.Result, error) {
	res, err := r.refuse(ctx, ak, before, v1alpha1.ReasonLiteLLMUnavailable, "LiteLLM admin API unavailable; retrying", true)
	if err == nil {
		// The cause names a route and a status, never a key secret (the client redacts it).
		logf.FromContext(ctx).Info("LiteLLM unavailable, retrying", "error", cause.Error(), "retryAfter", r.retryAfter())
	}
	return res, err
}

// setReady sets the Ready condition of ak and reports whether it changed.
func (r *Reconciler) setReady(ak *v1alpha1.ApiKey, status metav1.ConditionStatus, reason, msg string) bool {
	return meta.SetStatusCondition(&ak.Status.Conditions, metav1.Condition{
		Type:               v1alpha1.ConditionReady,
		Status:             status,
		Reason:             reason,
		Message:            msg,
		ObservedGeneration: ak.Generation,
	})
}

// updateStatus writes the status of ak through the status subresource when it
// differs from before.
func (r *Reconciler) updateStatus(ctx context.Context, ak *v1alpha1.ApiKey, before *v1alpha1.ApiKeyStatus) error {
	if equality.Semantic.DeepEqual(*before, ak.Status) {
		return nil
	}
	if err := r.Client.Status().Update(ctx, ak); err != nil {
		return fmt.Errorf("update status: %w", err)
	}
	return nil
}

func (r *Reconciler) reader() client.Reader {
	if r.APIReader != nil {
		return r.APIReader
	}
	return r.Client
}

func (r *Reconciler) now() time.Time {
	if r.Clock != nil {
		return r.Clock()
	}
	return time.Now()
}

func (r *Reconciler) retryAfter() time.Duration {
	if r.RetryAfter > 0 {
		return r.RetryAfter
	}
	return DefaultRetryAfter
}
