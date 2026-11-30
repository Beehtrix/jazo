// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package modeldeployment

import (
	"context"
	"fmt"
	"slices"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"jazo.ai/platform/api/v1alpha1"
	"jazo.ai/platform/internal/operator/common"
)

// LiteLLM load-balances every entry registered under the same model_name.
// Each served name therefore has a single owner, so that a request never
// lands on another tenant's instance:
//   - the model of a dedicated instance (namespace labelled jazo.ai/tenant: <t>)
//     is served as "<t>/<spec.model>", that of a shared instance as spec.model;
//   - the model name and every alias belong to their oldest declarer.

// Resolve splits the served names of md (its model name, then its aliases)
// across every ModelDeployment of the cluster: a name belongs to its oldest
// declarer (creationTimestamp, then namespace and name). It returns the names
// md owns, in that order, and the others mapped to the "namespace/name" of
// their owner. A ModelDeployment being deleted has released its names.
func Resolve(ctx context.Context, c client.Client, md *v1alpha1.ModelDeployment) (owned []string, conflicts map[string]string, err error) {
	var list v1alpha1.ModelDeploymentList
	if err := c.List(ctx, &list); err != nil {
		return nil, nil, fmt.Errorf("list ModelDeployments: %w", err)
	}
	tenants := map[string]string{} // namespace → tenant, "" for a shared namespace
	declared := func(o *v1alpha1.ModelDeployment) ([]string, error) {
		t, ok := tenants[o.Namespace]
		if !ok {
			var err error
			if t, err = tenantOf(ctx, c, o.Namespace); err != nil {
				return nil, err
			}
			tenants[o.Namespace] = t
		}
		return declaredNames(o, t), nil
	}

	owner := map[string]*v1alpha1.ModelDeployment{}
	for i := range list.Items {
		o := &list.Items[i]
		if (o.Namespace == md.Namespace && o.Name == md.Name) || !o.DeletionTimestamp.IsZero() || !older(o, md) {
			continue
		}
		names, err := declared(o)
		if err != nil {
			return nil, nil, err
		}
		for _, n := range names {
			if cur := owner[n]; cur == nil || older(o, cur) {
				owner[n] = o
			}
		}
	}
	names, err := declared(md)
	if err != nil {
		return nil, nil, err
	}
	for _, n := range names {
		o := owner[n]
		if o == nil {
			owned = append(owned, n)
			continue
		}
		if conflicts == nil {
			conflicts = map[string]string{}
		}
		conflicts[n] = o.Namespace + "/" + o.Name
	}
	return owned, conflicts, nil
}

// ServedModelName is the name the model of md is served under: spec.model
// for a shared instance, "<tenant>/<spec.model>" in the namespace of tenant.
func ServedModelName(md *v1alpha1.ModelDeployment, tenantName string) string {
	if tenantName == "" {
		return md.Spec.Model
	}
	return tenantName + "/" + md.Spec.Model
}

// declaredNames returns the model name of md then its aliases, without duplicates.
func declaredNames(md *v1alpha1.ModelDeployment, tenantName string) []string {
	names := []string{ServedModelName(md, tenantName)}
	for _, a := range md.Spec.Aliases {
		if !slices.Contains(names, a) {
			names = append(names, a)
		}
	}
	return names
}

// tenantOf returns the tenant named by the jazo.ai/tenant label of namespace
// ns, empty for a shared namespace (or one already gone).
func tenantOf(ctx context.Context, c client.Client, ns string) (string, error) {
	var n corev1.Namespace
	if err := c.Get(ctx, client.ObjectKey{Name: ns}, &n); err != nil {
		if apierrors.IsNotFound(err) {
			return "", nil
		}
		return "", fmt.Errorf("get namespace %s: %w", ns, err)
	}
	return n.Labels[common.LabelTenant], nil
}

// older reports whether a was declared before b.
func older(a, b *v1alpha1.ModelDeployment) bool {
	if !a.CreationTimestamp.Equal(&b.CreationTimestamp) {
		return a.CreationTimestamp.Before(&b.CreationTimestamp)
	}
	if a.Namespace != b.Namespace {
		return a.Namespace < b.Namespace
	}
	return a.Name < b.Name
}

// otherDeployments maps a ModelDeployment that released served names to every
// other ModelDeployment, so that a conflicting declarer takes them over.
func (r *Reconciler) otherDeployments(ctx context.Context, obj client.Object) []reconcile.Request {
	var list v1alpha1.ModelDeploymentList
	if err := r.Client.List(ctx, &list); err != nil {
		return nil
	}
	var reqs []reconcile.Request
	for _, md := range list.Items {
		if md.Namespace == obj.GetNamespace() && md.Name == obj.GetName() {
			continue
		}
		reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKey{Namespace: md.Namespace, Name: md.Name}})
	}
	return reqs
}

// namesReleased passes the events after which a served name may change
// owner: the deletion of a ModelDeployment (requested, or the object gone)
// and a change of its model or aliases.
var namesReleased = predicate.Funcs{
	CreateFunc:  func(event.CreateEvent) bool { return false },
	GenericFunc: func(event.GenericEvent) bool { return false },
	DeleteFunc:  func(event.DeleteEvent) bool { return true },
	UpdateFunc: func(e event.UpdateEvent) bool {
		oldMD, ok1 := e.ObjectOld.(*v1alpha1.ModelDeployment)
		newMD, ok2 := e.ObjectNew.(*v1alpha1.ModelDeployment)
		if !ok1 || !ok2 {
			return false
		}
		deleting := oldMD.DeletionTimestamp.IsZero() && !newMD.DeletionTimestamp.IsZero()
		return deleting || oldMD.Spec.Model != newMD.Spec.Model || !slices.Equal(oldMD.Spec.Aliases, newMD.Spec.Aliases)
	},
}
