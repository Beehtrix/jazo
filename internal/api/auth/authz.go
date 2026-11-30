// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package auth

import "fmt"

// Action is something a caller may be allowed to do. The zero value means
// "no action": a route declaring it is a bug that the route tests catch, and
// Can refuses it.
type Action int

// The actions of the API. Adding one means deciding its row in the matrix
// below (rules) and in TestCan_matrix.
const (
	// Authenticated is granted to any valid token, with or without a role.
	Authenticated Action = iota + 1
	// TenantRead reads a tenant and its objects (keys, models in use).
	TenantRead
	// ModelRead reads the models of a tenant.
	ModelRead
	// KeyRead lists the API keys of a tenant.
	KeyRead
	// TenantMetricsRead reads the usage metrics of a tenant.
	TenantMetricsRead
	// CatalogRead reads the model catalogue (as a member of a tenant).
	CatalogRead
	// KeyWrite issues and revokes the API keys of a tenant.
	KeyWrite
	// AuditRead reads the audit log of a tenant.
	AuditRead
	// AuditReadEndUser reads the end-user fields of the audit log.
	AuditReadEndUser
	// ErasureRead reads the erasure requests.
	ErasureRead
	// TenantWrite creates, changes and deletes tenants.
	TenantWrite
	// ModelWrite deploys and removes models.
	ModelWrite
	// PlatformMetricsRead reads the metrics of the whole platform.
	PlatformMetricsRead

	// actionEnd is one past the last action (not an action).
	actionEnd
)

var actionNames = map[Action]string{
	Authenticated: "Authenticated", TenantRead: "TenantRead", ModelRead: "ModelRead",
	KeyRead: "KeyRead", TenantMetricsRead: "TenantMetricsRead", CatalogRead: "CatalogRead",
	KeyWrite: "KeyWrite", AuditRead: "AuditRead", AuditReadEndUser: "AuditReadEndUser",
	ErasureRead: "ErasureRead", TenantWrite: "TenantWrite", ModelWrite: "ModelWrite",
	PlatformMetricsRead: "PlatformMetricsRead",
}

func (a Action) String() string {
	if n, ok := actionNames[a]; ok {
		return n
	}
	return fmt.Sprintf("Action(%d)", int(a))
}

// level is the lowest role that may perform an action.
type level int

const (
	anyone   level = iota + 1 // any valid token
	viewer                    // viewer of the tenant, or admin of it, or platform admin
	admin                     // admin of the tenant, or platform admin
	platform                  // platform admin only
)

// rules is the authorisation matrix. An action missing from it is refused.
var rules = map[Action]level{
	Authenticated:       anyone,
	TenantRead:          viewer,
	ModelRead:           viewer,
	KeyRead:             viewer,
	TenantMetricsRead:   viewer,
	CatalogRead:         viewer,
	KeyWrite:            admin,
	AuditRead:           admin,
	AuditReadEndUser:    platform,
	ErasureRead:         platform,
	TenantWrite:         platform,
	ModelWrite:          platform,
	PlatformMetricsRead: platform,
}

// Can reports whether id may perform a on tenant (the tenant of the request
// path, "" when the route has none). It denies by default: an unknown action,
// or a tenant-scoped action without a tenant, is refused to everyone but the
// platform administrators (who are refused unknown actions too).
func Can(id Identity, a Action, tenant string) bool {
	need, ok := rules[a]
	if !ok {
		return false
	}
	switch need {
	case anyone:
		return true
	case platform:
		return id.PlatformAdmin
	}
	if id.PlatformAdmin {
		return true
	}
	if tenant == "" {
		return false
	}
	if id.Admin[tenant] {
		return true
	}
	return need == viewer && id.Viewer[tenant]
}

// CanAnywhere reports whether id may perform a on at least one tenant: true
// for a platform administrator when Can holds, otherwise true iff Can(id, a, t)
// holds for some tenant t of id.Tenants(). It is only an entry gate for routes
// that do not name a tenant (a list, the catalogue) or whose tenant is
// optional: the handler must still restrict what it returns, and what it
// acts on, to the tenants of the caller.
func CanAnywhere(id Identity, a Action) bool {
	if id.PlatformAdmin {
		return Can(id, a, "")
	}
	for _, t := range id.Tenants() {
		if Can(id, a, t) {
			return true
		}
	}
	return false
}
