// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package v1alpha1

import (
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ApiKeySpec is the desired state of an ApiKey.
type ApiKeySpec struct { //nolint:revive // kind name fixed by the CRD contract
	// Name is the human-readable key name.
	Name string `json:"name,omitempty"`
	// Models restricts the key to these model aliases; empty = tenant default.
	Models []string `json:"models,omitempty"`
	// ExpiresAt is the optional expiry time of the key.
	ExpiresAt *metav1.Time `json:"expiresAt,omitempty"`
	// ExportTo lists Secrets of other namespaces that receive a copy of the
	// key (data key api-key), kept equal to the ApiKey Secret by the operator.
	// Entries are unique by (namespace, name): a list map keyed on both, which
	// the API server enforces without the CEL cost of a pairwise rule.
	// +kubebuilder:validation:MaxItems=4
	// +listType=map
	// +listMapKey=namespace
	// +listMapKey=name
	ExportTo []SecretExport `json:"exportTo,omitempty"`
}

// SecretExport names a Secret receiving a copy of the key of an ApiKey.
type SecretExport struct {
	// Namespace is the namespace of the copy; it must exist (the operator
	// does not create it).
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:XValidation:rule="self.matches('^[a-z0-9]([-a-z0-9]*[a-z0-9])?$')",message="namespace must be a DNS label: lowercase letters, digits and '-'"
	Namespace string `json:"namespace"`
	// Name is the name of the copy. Names ending in -apikey are reserved for
	// the ApiKey Secrets themselves: an export can neither squat the Secret
	// of a future ApiKey of another tenant nor target its own Secret.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:XValidation:rule="self.matches('^[a-z0-9]([-a-z0-9]*[a-z0-9])?([.][a-z0-9]([-a-z0-9]*[a-z0-9])?)*$')",message="name must be a DNS subdomain: lowercase letters, digits, '-' and '.'"
	// +kubebuilder:validation:XValidation:rule="!self.endsWith('-apikey')",message="name must not end in -apikey (reserved for ApiKey Secrets)"
	Name string `json:"name"`
}

// ApiKeyStatus is the observed state of an ApiKey.
type ApiKeyStatus struct { //nolint:revive // kind name fixed by the CRD contract
	// SecretRef points to the Secret holding the generated key.
	SecretRef *corev1.LocalObjectReference `json:"secretRef,omitempty"`
	// KeyAlias is the LiteLLM alias of the key.
	KeyAlias string `json:"keyAlias,omitempty"`
	// Conditions report the reconciliation state.
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="Secret",type=string,JSONPath=`.status.secretRef.name`
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`

// ApiKey is an API key issued to a tenant.
type ApiKey struct { //nolint:revive // kind name fixed by the CRD contract
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ApiKeySpec   `json:"spec,omitempty"`
	Status ApiKeyStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// ApiKeyList is a list of ApiKey.
type ApiKeyList struct { //nolint:revive // kind name fixed by the CRD contract
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ApiKey `json:"items"`
}

func init() {
	register(&ApiKey{}, &ApiKeyList{})
}
