// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package apikey

import (
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	"jazo.ai/platform/api/v1alpha1"
	"jazo.ai/platform/internal/operator/common"
)

const (
	// SecretKey is the data key of the Secret holding the LiteLLM key.
	SecretKey = "api-key"
	// LabelApiKey marks the Secret with its ApiKey (common.LabelTenant with its tenant).
	LabelApiKey = "jazo.ai/apikey" //nolint:revive // kind name fixed by the CRD contract
)

// newSecret returns the Secret of ak holding secret.
func newSecret(ak *v1alpha1.ApiKey, tenant, secret string) *corev1.Secret {
	s := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: ak.Namespace, Name: SecretName(ak.Name)}}
	fillSecret(s, ak, tenant, secret)
	return s
}

// fillSecret sets the type, labels, controller reference and data of s for
// ak, keeping its other labels.
func fillSecret(s *corev1.Secret, ak *v1alpha1.ApiKey, tenant, secret string) {
	s.Type = corev1.SecretTypeOpaque
	if s.Labels == nil {
		s.Labels = map[string]string{}
	}
	s.Labels[common.LabelTenant] = tenant
	s.Labels[LabelApiKey] = ak.Name
	s.OwnerReferences = []metav1.OwnerReference{{
		APIVersion: v1alpha1.GroupVersion.String(),
		Kind:       "ApiKey",
		Name:       ak.Name,
		UID:        ak.UID,
		Controller: ptr.To(true),
	}}
	s.Data = map[string][]byte{SecretKey: []byte(secret)}
}

// controlledBy reports whether s is controlled by ak.
func controlledBy(s *corev1.Secret, ak *v1alpha1.ApiKey) bool {
	ref := metav1.GetControllerOf(s)
	return ref != nil && ref.UID == ak.UID
}
