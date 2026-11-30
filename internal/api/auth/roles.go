// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package auth

import (
	"strings"

	"jazo.ai/platform/internal/product"
)

// platformAdminsGroup is the Keycloak group of the platform administrators,
// as it appears in the token (full path).
const platformAdminsGroup = "/" + product.ReservedTenantName

// RolesFromGroups derives the roles of a caller from the `groups` claim, which
// holds full group paths with a leading slash:
//
//	/platform-admins            platform administrator
//	/tenants/<t>/<t>.admins     administrator of tenant t
//	/tenants/<t>/<t>.viewers    viewer of tenant t
//
// The match is exact and anything else grants nothing: membership of the
// parent group /tenants/<t> (chat access) is not a role, nor is a group of
// another tenant, a nested group, a path without the leading slash or a tenant
// segment that is not a valid tenant name. The maps are never nil. The paths
// mirror tenant.AdminGroupPath and tenant.ViewerGroupPath of the operator,
// which a test keeps in step (the operator is not imported here).
func RolesFromGroups(groups []string) (platformAdmin bool, admin, viewer map[string]bool) {
	admin, viewer = map[string]bool{}, map[string]bool{}
	for _, g := range groups {
		if g == platformAdminsGroup {
			platformAdmin = true
			continue
		}
		parts := strings.Split(g, "/")
		// "/tenants/<t>/<t>.<role>" splits into "", "tenants", <t>, <t>.<role>.
		if len(parts) != 4 || parts[0] != "" || parts[1] != "tenants" {
			continue
		}
		name, leaf := parts[2], parts[3]
		if product.ValidTenantName(name) != nil {
			continue
		}
		switch leaf {
		case name + ".admins":
			admin[name] = true
		case name + ".viewers":
			viewer[name] = true
		}
	}
	return platformAdmin, admin, viewer
}
