// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package apikey

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"jazo.ai/platform/api/v1alpha1"
)

const (
	// LabelExportedFrom marks an exported copy with the namespace of its ApiKey.
	LabelExportedFrom = "jazo.ai/exported-from"
	// AnnotationSource names the Secret an exported copy is taken from (<namespace>/<name>-apikey).
	AnnotationSource = "jazo.ai/source"
)

// errExportLabel reports an ApiKey whose copy label <namespace>.<name> is not
// a valid label value (longer than 63 characters): it cannot be exported.
var errExportLabel = errors.New("namespace.name of the ApiKey is not a valid label value")

// exportProblems lists the export targets left untouched by syncExports.
type exportProblems struct {
	// conflicts name the targets that exist and are not copies of the ApiKey.
	conflicts []string
	// missing name the targets (namespace/name) whose namespace does not exist.
	missing []string
}

func (p exportProblems) empty() bool { return len(p.conflicts) == 0 && len(p.missing) == 0 }

// reason returns the Ready reason and message of the problems, after base.
func (p exportProblems) reason(base string) (string, string) {
	var parts []string
	if len(p.conflicts) > 0 {
		parts = append(parts, "export blocked, Secret not owned by this ApiKey: "+strings.Join(p.conflicts, ", "))
	}
	if len(p.missing) > 0 {
		parts = append(parts, "export waiting, namespace not found: "+strings.Join(p.missing, ", "))
	}
	msg := base + "; " + strings.Join(parts, "; ")
	if len(p.conflicts) > 0 {
		return v1alpha1.ReasonExportConflict, msg
	}
	return v1alpha1.ReasonExportNamespaceMissing, msg
}

// copyLabel returns the jazo.ai/apikey label of the copies of ak: <namespace>.<name>.
// (The ApiKey Secret itself carries <name> and no jazo.ai/exported-from label.)
func copyLabel(ak *v1alpha1.ApiKey) string { return ak.Namespace + "." + ak.Name }

// copySource returns the jazo.ai/source annotation of the copies of ak.
func copySource(ak *v1alpha1.ApiKey) string { return ak.Namespace + "/" + SecretName(ak.Name) }

// isCopyOf reports whether s is an exported copy of ak. Cross-namespace owner
// references are invalid, so ownership is carried by labels and annotation.
func isCopyOf(s *corev1.Secret, ak *v1alpha1.ApiKey) bool {
	return s.Labels[LabelApiKey] == copyLabel(ak) &&
		s.Labels[LabelExportedFrom] == ak.Namespace &&
		s.Annotations[AnnotationSource] == copySource(ak)
}

// fillCopy sets the type, ownership labels and annotation, and data of the
// copy s of ak holding value, keeping its other labels and annotations.
func fillCopy(s *corev1.Secret, ak *v1alpha1.ApiKey, value string) {
	if s.Type == "" {
		s.Type = corev1.SecretTypeOpaque
	}
	if s.Labels == nil {
		s.Labels = map[string]string{}
	}
	s.Labels[LabelApiKey] = copyLabel(ak)
	s.Labels[LabelExportedFrom] = ak.Namespace
	if s.Annotations == nil {
		s.Annotations = map[string]string{}
	}
	s.Annotations[AnnotationSource] = copySource(ak)
	s.Data = map[string][]byte{SecretKey: []byte(value)}
}

// copyHolds reports whether the copy s holds exactly value.
func copyHolds(s *corev1.Secret, value string) bool {
	v, ok := s.Data[SecretKey]
	return ok && len(s.Data) == 1 && string(v) == value
}

// exportable reports whether ak can carry copies (its copy label is valid).
func exportable(ak *v1alpha1.ApiKey) bool {
	return len(validation.IsValidLabelValue(copyLabel(ak))) == 0
}

// syncExports makes every target of spec.exportTo a copy of the key value,
// and deletes the copies of ak no longer listed. A target that exists and is
// not a copy of ak (or is the ApiKey Secret itself) is never touched, nor is
// a missing namespace created: both are returned as problems.
func (r *Reconciler) syncExports(ctx context.Context, ak *v1alpha1.ApiKey, value string) (exportProblems, error) {
	var p exportProblems
	if !exportable(ak) {
		if len(ak.Spec.ExportTo) > 0 {
			return p, errExportLabel
		}
		return p, nil // no copy can carry its label: nothing to clean up
	}
	for _, e := range ak.Spec.ExportTo {
		target := e.Namespace + "/" + e.Name
		// Defence in depth: the CRD already refuses names ending in -apikey.
		if e.Namespace == ak.Namespace && e.Name == SecretName(ak.Name) {
			p.conflicts = append(p.conflicts, target+" (the ApiKey Secret itself)")
			continue
		}
		missing, conflict, err := r.syncCopy(ctx, ak, e, value)
		if err != nil {
			return p, err
		}
		switch {
		case missing:
			p.missing = append(p.missing, target)
		case conflict:
			p.conflicts = append(p.conflicts, target)
		}
	}
	// The routine sweep reads the cache (the Secret informer is already
	// cluster-wide): a copy missing from a stale cache is caught by the
	// reconcile its own creation event triggers.
	return p, r.deleteCopies(ctx, r.Client, ak, ak.Spec.ExportTo)
}

// syncCopy makes the target e a copy of ak holding value. It reports a
// missing (or terminating) namespace, or a target owned by something else.
func (r *Reconciler) syncCopy(ctx context.Context, ak *v1alpha1.ApiKey, e v1alpha1.SecretExport, value string) (missing, conflict bool, err error) {
	var ns corev1.Namespace
	if err := r.Client.Get(ctx, client.ObjectKey{Name: e.Namespace}, &ns); err != nil {
		if apierrors.IsNotFound(err) {
			return true, false, nil
		}
		return false, false, fmt.Errorf("get namespace %s: %w", e.Namespace, err)
	}
	if !ns.DeletionTimestamp.IsZero() {
		return true, false, nil
	}
	var sec corev1.Secret
	err = r.reader().Get(ctx, client.ObjectKey{Namespace: e.Namespace, Name: e.Name}, &sec)
	if apierrors.IsNotFound(err) {
		c := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: e.Namespace, Name: e.Name}}
		fillCopy(c, ak, value)
		if err := r.Client.Create(ctx, c); err != nil {
			if apierrors.IsNotFound(err) {
				return true, false, nil // the namespace went away since the read
			}
			return false, false, fmt.Errorf("create export %s/%s: %w", e.Namespace, e.Name, err)
		}
		logf.FromContext(ctx).Info("ApiKey Secret exported", "target", e.Namespace+"/"+e.Name)
		return false, false, nil
	}
	if err != nil {
		return false, false, fmt.Errorf("get export %s/%s: %w", e.Namespace, e.Name, err)
	}
	if !isCopyOf(&sec, ak) {
		return false, true, nil
	}
	if copyHolds(&sec, value) {
		return false, false, nil
	}
	fillCopy(&sec, ak, value)
	if err := r.Client.Update(ctx, &sec); err != nil {
		return false, false, fmt.Errorf("update export %s/%s: %w", e.Namespace, e.Name, err)
	}
	logf.FromContext(ctx).Info("ApiKey Secret export updated", "target", e.Namespace+"/"+e.Name)
	return false, false, nil
}

// deleteCopies deletes the copies of ak (listed by label in every namespace
// through reader) that keep does not name.
func (r *Reconciler) deleteCopies(ctx context.Context, reader client.Reader, ak *v1alpha1.ApiKey, keep []v1alpha1.SecretExport) error {
	if !exportable(ak) {
		return nil
	}
	var list corev1.SecretList
	if err := reader.List(ctx, &list, client.MatchingLabels{
		LabelApiKey: copyLabel(ak), LabelExportedFrom: ak.Namespace,
	}); err != nil {
		return fmt.Errorf("list exports: %w", err)
	}
	for i := range list.Items {
		s := &list.Items[i]
		if !isCopyOf(s, ak) || slices.Contains(keep, v1alpha1.SecretExport{Namespace: s.Namespace, Name: s.Name}) {
			continue
		}
		if err := r.Client.Delete(ctx, s, client.Preconditions{UID: &s.UID}); client.IgnoreNotFound(err) != nil {
			return fmt.Errorf("delete export %s/%s: %w", s.Namespace, s.Name, err)
		}
		logf.FromContext(ctx).Info("ApiKey Secret export deleted", "target", s.Namespace+"/"+s.Name)
	}
	return nil
}

// keyOfCopy maps an exported copy to its ApiKey, so a copy deleted or edited
// by hand is restored promptly.
func keyOfCopy(_ context.Context, obj client.Object) []reconcile.Request {
	ns := obj.GetLabels()[LabelExportedFrom]
	name, ok := strings.CutPrefix(obj.GetLabels()[LabelApiKey], ns+".")
	if ns == "" || !ok || name == "" {
		return nil
	}
	return []reconcile.Request{{NamespacedName: client.ObjectKey{Namespace: ns, Name: name}}}
}

// isCopy selects the Secrets carrying the jazo.ai/exported-from label.
func isCopy(obj client.Object) bool {
	_, ok := obj.GetLabels()[LabelExportedFrom]
	return ok
}
