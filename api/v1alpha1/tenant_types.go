// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package v1alpha1

import (
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// TenantSpec is the desired state of a Tenant.
type TenantSpec struct {
	// DisplayName is the human-readable tenant name.
	DisplayName string `json:"displayName,omitempty"`
	// GPUQuota caps the GPUs the tenant can use.
	GPUQuota resource.Quantity `json:"gpuQuota,omitempty"`
	// TokenQuotaPerMonth caps the tokens consumed per calendar month.
	TokenQuotaPerMonth int64 `json:"tokenQuotaPerMonth,omitempty"`
	// AllowedModels lists the model aliases the tenant may call.
	AllowedModels []string `json:"allowedModels,omitempty"`
	// OIDCGroups lists the Keycloak groups mapped to this tenant.
	OIDCGroups []string `json:"oidcGroups,omitempty"`
	// StorePrompts enables prompt storage for the tenant.
	StorePrompts bool `json:"storePrompts,omitempty"`
	// Chat configures the chat interface (Open WebUI) for the tenant.
	Chat *TenantChat `json:"chat,omitempty"`
}

// TenantChat configures the chat interface for a tenant.
type TenantChat struct {
	// Enabled makes the tenant the account of the chat interface: the
	// operator issues its ApiKey chat, exports it to jazo-chat and writes the
	// Open WebUI connection (Secret jazo-chat/openwebui-connections). Open
	// WebUI v0.13 cannot restrict a connection to the Keycloak groups of a
	// tenant declaratively (ADR 0007), so a single connection is published:
	// when several tenants enable the chat, the oldest one is used and the
	// others get a ChatTenantIgnored event.
	Enabled bool `json:"enabled,omitempty"`
}

// TenantUsage is the token consumption of the current month.
type TenantUsage struct {
	// Month is the accounting month, formatted YYYY-MM.
	Month string `json:"month,omitempty"`
	// Tokens is the number of tokens consumed in Month.
	Tokens int64 `json:"tokens,omitempty"`
}

// TenantStatus is the observed state of a Tenant.
type TenantStatus struct {
	Usage TenantUsage `json:"usage,omitempty"`
	// Conditions report the reconciliation state.
	Conditions []metav1.Condition `json:"conditions,omitempty"`
	// Namespace is the namespace created for the tenant.
	Namespace string `json:"namespace,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster
// +kubebuilder:printcolumn:name="DisplayName",type=string,JSONPath=`.spec.displayName`
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
// +kubebuilder:validation:XValidation:rule="size(self.metadata.name) <= 56",message="tenant name must be at most 56 characters"
// +kubebuilder:validation:XValidation:rule="self.metadata.name.matches('^[a-z0-9]([-a-z0-9]*[a-z0-9])?$')",message="tenant name must be a DNS label: lowercase letters, digits and '-'"

// Tenant is a customer organisation with its quotas and access rules. Its
// name is at most 56 characters and a DNS label, so that the namespace
// tenant-<name> is one too.
type Tenant struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   TenantSpec   `json:"spec,omitempty"`
	Status TenantStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// TenantList is a list of Tenant.
type TenantList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Tenant `json:"items"`
}

func init() {
	register(&Tenant{}, &TenantList{})
}
