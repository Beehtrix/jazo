// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// Package modeldeployment reconciles the ModelDeployment resource: the
// inference workload of a catalogue model (llama.cpp on CPU or vLLM on GPU:
// model cache, Deployment, Service, ServiceMonitor, KEDA ScaledObject) and
// its registration in LiteLLM under the model name and the aliases it owns.
package modeldeployment

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/tools/events"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	"jazo.ai/platform/api/v1alpha1"
	"jazo.ai/platform/internal/catalog"
	"jazo.ai/platform/internal/litellm"
	"jazo.ai/platform/internal/operator/common"
	"jazo.ai/platform/internal/operator/metrics"
	"jazo.ai/platform/internal/product"
)

const (
	// Finalizer holds a deleted ModelDeployment until its LiteLLM models are unregistered.
	Finalizer = "jazo.ai/modeldeployment"
	// DefaultRetryAfter is the requeue delay while LiteLLM is unavailable, and
	// the interval at which the phase of a model not yet running is observed.
	DefaultRetryAfter = 30 * time.Second
	// ReasonDownloadFailed is the reason of the warning event of a failed model download.
	ReasonDownloadFailed = "DownloadFailed"
)

// Reconciler reconciles ModelDeployment objects.
type Reconciler struct {
	Client client.Client
	// APIReader lists the pods of a model from the API server rather than a
	// cache of every pod of the cluster; nil means Client.
	APIReader client.Reader
	LiteLLM   litellm.AdminAPI
	// Catalog holds the models a ModelDeployment may name.
	Catalog catalog.Catalog
	// DefaultRuntime is the runtime of a ModelDeployment that sets none.
	DefaultRuntime v1alpha1.Runtime
	// AllowInternet lets the init container download a model that is not cached.
	AllowInternet bool
	// Images are the workload images; empty fields mean the pinned defaults.
	Images Images
	// Recorder emits the Kubernetes events of the ModelDeployment.
	Recorder events.EventRecorder
	// RetryAfter is the requeue delay while LiteLLM is unavailable or the
	// model is not running yet; zero means DefaultRetryAfter.
	RetryAfter time.Duration
	// HasKAI reports whether the KAI Scheduler is installed; it is called for
	// vLLM ModelDeployments only. Nil means not installed.
	HasKAI func() bool
	// SimulatedGPUShare is the GPU share counted for each ready replica of a
	// model without GPU (llama.cpp) in jazo_modeldeployment_gpu_allocated; 0
	// counts nothing (option --simulated-gpu-share, local profile only).
	SimulatedGPUShare float64
}

// SetupWithManager registers r with mgr: it watches ModelDeployments, the
// objects they own, and the events of other ModelDeployments that release a
// served name (deletion, model or alias change), so that a conflicting
// declarer takes it over. The KEDA and Prometheus Operator CRDs must be installed.
func (r *Reconciler) SetupWithManager(mgr ctrl.Manager) error {
	if err := requiredCRDs(mgr.GetRESTMapper()); err != nil {
		return err
	}
	sm := &unstructured.Unstructured{}
	sm.SetGroupVersionKind(ServiceMonitorGVK)
	so := &unstructured.Unstructured{}
	so.SetGroupVersionKind(ScaledObjectGVK)
	return ctrl.NewControllerManagedBy(mgr).
		Named("modeldeployment").
		For(&v1alpha1.ModelDeployment{}).
		Owns(&appsv1.Deployment{}).
		Owns(&corev1.Service{}).
		Owns(&corev1.PersistentVolumeClaim{}).
		Owns(&networkingv1.NetworkPolicy{}).
		Owns(sm).
		Owns(so).
		Watches(&v1alpha1.ModelDeployment{}, handler.EnqueueRequestsFromMapFunc(r.otherDeployments),
			builder.WithPredicates(namesReleased)).
		Complete(r)
}

// requiredCRDs reports a missing ScaledObject or ServiceMonitor kind
// descriptively, rather than as a cache sync timeout of the controller.
func requiredCRDs(mapper meta.RESTMapper) error {
	for _, c := range []struct {
		gvk         schema.GroupVersionKind
		crd, source string
	}{
		{ScaledObjectGVK, "scaledobjects.keda.sh", "KEDA"},
		{ServiceMonitorGVK, "servicemonitors.monitoring.coreos.com", "kube-prometheus-stack"},
	} {
		if _, err := mapper.RESTMapping(c.gvk.GroupKind(), c.gvk.Version); err != nil {
			return fmt.Errorf("CRD %s (%s) missing: install %s before the operator: %w", c.crd, c.gvk.Version, c.source, err)
		}
	}
	return nil
}

// note is an event emitted once the status that justifies it is written.
type note struct{ typ, reason, msg string }

// Reconcile implements reconcile.Reconciler. In order: look the model up in
// the catalogue, apply the workload, observe its phase, resolve the aliases,
// register the names it owns in LiteLLM, then write the status.
func (r *Reconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var md v1alpha1.ModelDeployment
	if err := r.Client.Get(ctx, req.NamespacedName, &md); err != nil {
		if apierrors.IsNotFound(err) {
			metrics.DeleteModelDeployment(req.Namespace, req.Name)
		}
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !md.DeletionTimestamp.IsZero() {
		return r.finalize(ctx, &md)
	}
	if controllerutil.AddFinalizer(&md, Finalizer) {
		if err := r.Client.Update(ctx, &md); err != nil {
			return ctrl.Result{}, fmt.Errorf("add finalizer: %w", err)
		}
	}
	before := md.Status.DeepCopy()
	// The defaults are rendered, never written back to the spec.
	spec := md.DeepCopy()
	v1alpha1.ApplyDefaults(spec)

	entry, ok := r.Catalog.Get(spec.Spec.Model)
	if !ok {
		return r.refuse(ctx, &md, before, "", v1alpha1.ReasonUnknownModel,
			fmt.Sprintf("model %q is not in the catalogue", spec.Spec.Model))
	}
	// The CLI refuses a gated entry too, but kubectl does not.
	if entry.Gated {
		return r.refuse(ctx, &md, before, PhaseFailed, v1alpha1.ReasonGatedModel, "modèle à accès restreint : non déployable")
	}
	rt := r.effectiveRuntime(spec, entry)
	if msg := runtimeProblem(rt, entry); msg != "" {
		return r.refuse(ctx, &md, before, "", v1alpha1.ReasonUnsupportedRuntime, msg)
	}
	w := workload{md: spec, entry: entry, runtime: rt, images: r.Images.withDefaults(), allowInternet: r.AllowInternet}
	noGPUNode := false
	if rt == v1alpha1.RuntimeVLLM {
		var res *ctrl.Result
		var err error
		if noGPUNode, res, err = r.prepareGPU(ctx, &md, before, &w); res != nil || err != nil {
			return ptr.Deref(res, ctrl.Result{}), err
		}
	}
	if err := r.applyWorkload(ctx, w); err != nil {
		// Ready must not keep claiming a workload that is not in place.
		var notes []note
		if r.setReady(&md, metav1.ConditionFalse, v1alpha1.ReasonApplyFailed,
			"the workload objects could not be applied; retrying") {
			notes = append(notes, note{corev1.EventTypeWarning, v1alpha1.ReasonApplyFailed, err.Error()})
		}
		if uerr := r.finish(ctx, &md, before, notes, nil); uerr != nil {
			return ctrl.Result{}, errors.Join(err, uerr)
		}
		return ctrl.Result{}, err
	}

	phaseBefore := md.Status.Phase
	failed, err := r.observe(ctx, &md, rt)
	if err != nil {
		return ctrl.Result{}, err
	}
	var notes []note
	// A runtime crash is reported by the Ready condition, with its own event.
	if md.Status.Phase == PhaseFailed && phaseBefore != PhaseFailed && failed.reason == ReasonDownloadFailed {
		notes = append(notes, note{corev1.EventTypeWarning, ReasonDownloadFailed, failed.msg})
	}

	owned, conflicts, err := Resolve(ctx, r.Client, &md)
	if err != nil {
		return ctrl.Result{}, err
	}
	notes = append(notes, setAliasConflict(&md, conflicts)...)
	served := owned

	if err := r.register(ctx, &md, entry, rt, served); err != nil {
		if litellm.IsUnavailable(err) {
			return r.unavailable(ctx, &md, before, notes, err)
		}
		// Ready must not keep claiming a registration that failed.
		if r.setReady(&md, metav1.ConditionFalse, v1alpha1.ReasonRegistrationFailed,
			"the model could not be registered in LiteLLM; retrying") {
			notes = append(notes, note{corev1.EventTypeWarning, v1alpha1.ReasonRegistrationFailed, err.Error()})
		}
		if uerr := r.finish(ctx, &md, before, notes, nil); uerr != nil {
			return ctrl.Result{}, errors.Join(err, uerr)
		}
		return ctrl.Result{}, err
	}

	servedMsg := "LiteLLM serves it as " + strings.Join(served, ", ")
	if len(served) == 0 {
		servedMsg = "LiteLLM serves it under no name: every name it declares is owned by an older ModelDeployment"
	}
	status, reason, msg := metav1.ConditionTrue, v1alpha1.ReasonReconciled, runtimeLabel(rt)+" workload applied; "+servedMsg
	switch {
	case failed.reason == v1alpha1.ReasonRuntimeCrash:
		status, reason, msg = metav1.ConditionFalse, failed.reason, failed.msg
	case noGPUNode && md.Status.Phase != PhaseRunning:
		// The Deployment is in place: its pods start by themselves when a
		// GPU node joins; the requeue below observes it.
		md.Status.Phase = PhasePending
		status, reason, msg = metav1.ConditionFalse, v1alpha1.ReasonNoGPUNode, "aucun nœud GPU"
	}
	if r.setReady(&md, status, reason, msg) {
		typ := corev1.EventTypeNormal
		if status != metav1.ConditionTrue {
			typ = corev1.EventTypeWarning
		}
		notes = append(notes, note{typ, reason, msg})
	}
	if err := r.finish(ctx, &md, before, notes, served); err != nil {
		return ctrl.Result{}, err
	}
	if md.Status.Phase != PhaseRunning {
		// Pods and nodes are not watched: observe the download, the start
		// and the arrival of a GPU node until the model runs.
		return ctrl.Result{RequeueAfter: r.retryAfter()}, nil
	}
	return ctrl.Result{}, nil
}

// runtimeLabel names runtime rt in the Ready message.
func runtimeLabel(rt v1alpha1.Runtime) string {
	if rt == v1alpha1.RuntimeVLLM {
		return "vLLM"
	}
	return "llama.cpp"
}

// effectiveRuntime is the runtime md runs: spec.runtime, else the runtime the
// catalogue entry is packaged for, else the operator default, else llamacpp.
// A vllm entry is thus deployed without spec.runtime.
func (r *Reconciler) effectiveRuntime(md *v1alpha1.ModelDeployment, entry catalog.Entry) v1alpha1.Runtime {
	switch {
	case md.Spec.Runtime != "":
		return md.Spec.Runtime
	case entry.Runtime != "":
		return v1alpha1.Runtime(entry.Runtime)
	case r.DefaultRuntime != "":
		return r.DefaultRuntime
	}
	return v1alpha1.RuntimeLlamaCPP
}

// prepareGPU completes w for vLLM: KAI placement (the queue of the owning
// tenant) and the GPU check. A fraction without KAI, or a GPU share too small
// for the model, is refused before any Deployment; what served an earlier spec
// (Deployment, ScaledObject, LiteLLM registration) is deleted (res is then the
// result of the refusal). noGPUNode reports that no
// node is labelled as a GPU node: the workload is applied anyway.
func (r *Reconciler) prepareGPU(ctx context.Context, md *v1alpha1.ModelDeployment, before *v1alpha1.ModelDeploymentStatus, w *workload) (noGPUNode bool, res *ctrl.Result, err error) {
	w.kai = r.HasKAI != nil && r.HasKAI()
	refuse := func(reason, msg string) (bool, *ctrl.Result, error) {
		// Stop what served an earlier, accepted spec: the Deployment, its
		// ScaledObject (KEDA would scale a Deployment that is gone) and the
		// LiteLLM registration (a route to nothing).
		so := &unstructured.Unstructured{}
		so.SetGroupVersionKind(ScaledObjectGVK)
		for _, o := range []client.Object{so, &appsv1.Deployment{}} {
			if err := r.deleteOwned(ctx, md, md.Name, o); err != nil {
				return false, nil, err
			}
		}
		if err := r.unregister(ctx, md); err != nil {
			if litellm.IsUnavailable(err) {
				res, uerr := r.unavailable(ctx, md, before, nil, err)
				return false, &res, uerr
			}
			return false, nil, err
		}
		if _, err := r.refuse(ctx, md, before, PhaseFailed, reason, msg); err != nil {
			return false, nil, err
		}
		// The nodes and the KAI installation can change without an event.
		return false, &ctrl.Result{RequeueAfter: r.retryAfter()}, nil
	}
	if w.md.Spec.GPU.Fraction != "" && !w.kai {
		return refuse(v1alpha1.ReasonUnsupportedRuntime, "les fractions de GPU exigent KAI")
	}
	if w.kai {
		t, err := tenantOf(ctx, r.Client, md.Namespace)
		if err != nil {
			return false, nil, err
		}
		if t == "" {
			// A shared namespace (jazo-models) belongs to the default tenant.
			t = product.DefaultTenant
		}
		w.queue = common.TenantNamespace(t)
	}
	inv, err := r.gpuNodes(ctx)
	if err != nil {
		return false, nil, err
	}
	if msg := memoryProblem(inv, w.md.Spec.GPU, w.entry.MinGPUMemoryGiB); msg != "" {
		return refuse(v1alpha1.ReasonInsufficientGPUMemory, msg)
	}
	return inv.nodes == 0, nil, nil
}

// runtimeProblem explains why the catalogue entry cannot run on runtime rt,
// empty when it can: an entry packaged for a runtime runs on it only, and
// vLLM needs a Hugging Face repository.
func runtimeProblem(rt v1alpha1.Runtime, entry catalog.Entry) string {
	if entry.Runtime != "" && entry.Runtime != string(rt) {
		return fmt.Sprintf("catalogue model %q is packaged for runtime %q, not %q", entry.Name, entry.Runtime, rt)
	}
	if rt == v1alpha1.RuntimeVLLM && entry.Repo == "" {
		return fmt.Sprintf("catalogue model %q has no Hugging Face repository: it cannot run on %q", entry.Name, rt)
	}
	return ""
}

// applyWorkload server-side applies the objects of w. The Deployment keeps
// its name and selector across runtimes, so a runtime change is applied over
// it; the cache PVC of the other runtime is then deleted.
func (r *Reconciler) applyWorkload(ctx context.Context, w workload) error {
	cache, dep, staleCache := w.cache(), w.deployment(), HFCacheName(w.md.Name)
	if w.runtime == v1alpha1.RuntimeVLLM {
		cache, dep, staleCache = w.hfCache(), w.vllmDeployment(), CacheName(w.md.Name)
	}
	for _, c := range []struct {
		what string
		ac   runtime.ApplyConfiguration
	}{
		{"model cache PVC", cache},
		{"deployment", dep},
		{"service", w.service()},
		{"service monitor", client.ApplyConfigurationFromUnstructured(w.serviceMonitor())},
		{"scaled object", client.ApplyConfigurationFromUnstructured(w.scaledObject())},
	} {
		if err := r.Client.Apply(ctx, c.ac, client.FieldOwner(common.FieldManager), client.ForceOwnership); err != nil {
			return fmt.Errorf("apply %s: %w", c.what, err)
		}
	}
	if err := r.deleteOwned(ctx, w.md, staleCache, &corev1.PersistentVolumeClaim{}); err != nil {
		return err
	}
	if w.allowInternet {
		if err := r.Client.Apply(ctx, w.downloadPolicy(), client.FieldOwner(common.FieldManager), client.ForceOwnership); err != nil {
			return fmt.Errorf("apply download network policy: %w", err)
		}
		return nil
	}
	// The Internet is no longer allowed (operator restarted with another
	// configuration): drop a download policy rendered earlier.
	return r.deleteOwned(ctx, w.md, DownloadPolicyName(w.md.Name), &networkingv1.NetworkPolicy{})
}

// deleteOwned deletes object name of the namespace of md into obj when md controls it.
func (r *Reconciler) deleteOwned(ctx context.Context, md *v1alpha1.ModelDeployment, name string, obj client.Object) error {
	err := r.reader().Get(ctx, client.ObjectKey{Namespace: md.Namespace, Name: name}, obj)
	if client.IgnoreNotFound(err) != nil && !meta.IsNoMatchError(err) {
		return fmt.Errorf("get %T %s: %w", obj, name, err)
	}
	if err != nil || !obj.GetDeletionTimestamp().IsZero() {
		return nil
	}
	if ref := metav1.GetControllerOf(obj); ref == nil || ref.UID != md.UID {
		return nil
	}
	if err := r.Client.Delete(ctx, obj); client.IgnoreNotFound(err) != nil {
		return fmt.Errorf("delete %T %s: %w", obj, name, err)
	}
	return nil
}

// setAliasConflict sets the AliasConflict condition of md from conflicts
// (served name → owner), removing it when there is none, and returns the
// events of a change.
func setAliasConflict(md *v1alpha1.ModelDeployment, conflicts map[string]string) []note {
	if len(conflicts) == 0 {
		if meta.RemoveStatusCondition(&md.Status.Conditions, v1alpha1.ConditionAliasConflict) {
			return []note{{corev1.EventTypeNormal, v1alpha1.ReasonReconciled, "no alias conflict left"}}
		}
		return nil
	}
	msg := common.FormatAliasConflict(conflicts)
	if meta.SetStatusCondition(&md.Status.Conditions, metav1.Condition{
		Type:               v1alpha1.ConditionAliasConflict,
		Status:             metav1.ConditionTrue,
		Reason:             v1alpha1.ReasonAliasConflict,
		Message:            msg,
		ObservedGeneration: md.Generation,
	}) {
		return []note{{corev1.EventTypeWarning, v1alpha1.ReasonAliasConflict, msg}}
	}
	return nil
}

// finalize unregisters the LiteLLM models of md, deletes the objects it
// controls (also garbage collected through the owner references) and removes
// the finalizer. The finalizer stays while LiteLLM cannot be reached.
func (r *Reconciler) finalize(ctx context.Context, md *v1alpha1.ModelDeployment) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(md, Finalizer) {
		metrics.DeleteModelDeployment(md.Namespace, md.Name)
		return ctrl.Result{}, nil
	}
	before := md.Status.DeepCopy()
	if err := r.unregister(ctx, md); err != nil {
		if litellm.IsUnavailable(err) {
			return r.unavailable(ctx, md, before, nil, err)
		}
		return ctrl.Result{}, err
	}
	if err := r.deleteWorkload(ctx, md); err != nil {
		return ctrl.Result{}, err
	}
	controllerutil.RemoveFinalizer(md, Finalizer)
	// NotFound: a pass on a stale cached copy after the finalizer was already removed.
	if err := r.Client.Update(ctx, md); client.IgnoreNotFound(err) != nil {
		return ctrl.Result{}, fmt.Errorf("remove finalizer: %w", err)
	}
	metrics.DeleteModelDeployment(md.Namespace, md.Name)
	return ctrl.Result{}, nil
}

// deleteWorkload deletes the rendered objects md controls. A kind whose CRD
// is not installed has nothing to delete.
func (r *Reconciler) deleteWorkload(ctx context.Context, md *v1alpha1.ModelDeployment) error {
	sm := &unstructured.Unstructured{}
	sm.SetGroupVersionKind(ServiceMonitorGVK)
	so := &unstructured.Unstructured{}
	so.SetGroupVersionKind(ScaledObjectGVK)
	objs := []struct {
		name string
		obj  client.Object
	}{
		{md.Name, so},
		{md.Name, sm},
		{md.Name, &corev1.Service{}},
		{md.Name, &appsv1.Deployment{}},
		{CacheName(md.Name), &corev1.PersistentVolumeClaim{}},
		{HFCacheName(md.Name), &corev1.PersistentVolumeClaim{}},
		{DownloadPolicyName(md.Name), &networkingv1.NetworkPolicy{}},
	}
	for _, o := range objs {
		if err := r.deleteOwned(ctx, md, o.name, o.obj); err != nil {
			return err
		}
	}
	return nil
}

// refuse records why md is not served: the phase becomes phase (empty or
// Failed), Ready turns False with reason and msg, nothing is rendered, and a
// warning event is emitted on the transition. The observed workload fields
// are cleared. refuse requeues nothing itself: a refusal that only a change
// of the spec (or of the operator configuration, at restart) can lift is
// final, and the GPU refusals of prepareGPU, which the nodes or KAI can lift
// without an event, return their own RequeueAfter.
func (r *Reconciler) refuse(ctx context.Context, md *v1alpha1.ModelDeployment, before *v1alpha1.ModelDeploymentStatus, phase, reason, msg string) (ctrl.Result, error) {
	md.Status.Phase, md.Status.Endpoint, md.Status.ReadyReplicas = phase, "", 0
	var notes []note
	if r.setReady(md, metav1.ConditionFalse, reason, msg) {
		notes = append(notes, note{corev1.EventTypeWarning, reason, msg})
	}
	return ctrl.Result{}, r.finish(ctx, md, before, notes, nil)
}

// unavailable records that LiteLLM is down: Ready turns False, a warning event
// is emitted on the transition, and the reconcile is retried after RetryAfter
// rather than with the error backoff.
func (r *Reconciler) unavailable(ctx context.Context, md *v1alpha1.ModelDeployment, before *v1alpha1.ModelDeploymentStatus, notes []note, cause error) (ctrl.Result, error) {
	const msg = "LiteLLM admin API unavailable; retrying"
	if r.setReady(md, metav1.ConditionFalse, v1alpha1.ReasonLiteLLMUnavailable, msg) {
		notes = append(notes, note{corev1.EventTypeWarning, v1alpha1.ReasonLiteLLMUnavailable, msg})
	}
	if err := r.finish(ctx, md, before, notes, nil); err != nil {
		return ctrl.Result{}, err
	}
	logf.FromContext(ctx).Info("LiteLLM unavailable, retrying", "error", cause.Error(), "retryAfter", r.retryAfter())
	return ctrl.Result{RequeueAfter: r.retryAfter()}, nil
}

// setReady sets the Ready condition of md and reports whether it changed.
func (r *Reconciler) setReady(md *v1alpha1.ModelDeployment, status metav1.ConditionStatus, reason, msg string) bool {
	return meta.SetStatusCondition(&md.Status.Conditions, metav1.Condition{
		Type:               v1alpha1.ConditionReady,
		Status:             status,
		Reason:             reason,
		Message:            msg,
		ObservedGeneration: md.Generation,
	})
}

// finish writes the status of md through the status subresource when it
// differs from before, emits notes, then publishes the metrics of md as
// written: served are the names registered in LiteLLM by this reconcile, nil
// when the registration did not run or failed.
func (r *Reconciler) finish(ctx context.Context, md *v1alpha1.ModelDeployment, before *v1alpha1.ModelDeploymentStatus, notes []note, served []string) error {
	if !equality.Semantic.DeepEqual(*before, md.Status) {
		if err := r.Client.Status().Update(ctx, md); err != nil {
			return fmt.Errorf("update status: %w", err)
		}
	}
	for _, n := range notes {
		r.Recorder.Eventf(md, nil, n.typ, n.reason, "Reconcile", "%s", n.msg)
	}
	return r.publishMetrics(ctx, md, served)
}

// publishMetrics publishes the gauges of md (internal/operator/metrics): its
// tenant (none for a shared namespace such as jazo-models), the GPUs of its
// ready replicas, its phase and the LiteLLM model IDs of served. A
// ModelDeployment being deleted keeps its series until the finalizer is removed.
func (r *Reconciler) publishMetrics(ctx context.Context, md *v1alpha1.ModelDeployment, served []string) error {
	if !md.DeletionTimestamp.IsZero() {
		return nil
	}
	tenant, err := tenantOf(ctx, r.Client, md.Namespace)
	if err != nil {
		return err
	}
	entry, _ := r.Catalog.Get(md.Spec.Model)
	rt := r.effectiveRuntime(md, entry)
	gpus := r.SimulatedGPUShare
	if rt == v1alpha1.RuntimeVLLM {
		gpus = replicaGPUs(md.Spec.GPU)
	}
	ids := make([]string, 0, len(served))
	for _, name := range served {
		ids = append(ids, ModelID(md, name))
	}
	metrics.SetModelDeployment(md, rt, tenant, tenant == "", gpus, ids, entry.Revision)
	return nil
}

func (r *Reconciler) reader() client.Reader {
	if r.APIReader != nil {
		return r.APIReader
	}
	return r.Client
}

func (r *Reconciler) retryAfter() time.Duration {
	if r.RetryAfter > 0 {
		return r.RetryAfter
	}
	return DefaultRetryAfter
}
