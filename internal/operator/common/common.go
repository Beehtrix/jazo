// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// Package common holds the names shared by the operator reconcilers (tenant,
// apikey, modeldeployment), so that none of them imports another.
package common

const (
	// FieldManager is the server-side apply field manager of the operator.
	FieldManager = "jazo-operator"
	// LabelTenant marks every object created for a tenant (and the tenant
	// namespace) with the tenant name.
	LabelTenant = "jazo.ai/tenant"
)

// TenantNamespace returns the namespace of tenant name.
func TenantNamespace(name string) string { return "tenant-" + name }
