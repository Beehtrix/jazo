// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package api

import (
	"net/http"

	"jazo.ai/platform/internal/api/auth"
)

// The closed list of the actions logged by logWrite: one per write route.
const (
	actionTenantCreate = "tenant.create"
	actionTenantPatch  = "tenant.patch"
	actionTenantDelete = "tenant.delete"
	actionModelCreate  = "model.create"
	actionModelDelete  = "model.delete"
	actionKeyCreate    = "key.create"
	actionKeyDelete    = "key.delete"
)

// logWrite records, at Info, who did what once a write has succeeded: the
// action, the tenant it concerns (empty for a shared model), the name of the
// object, and the subject and username of the verified identity. It never
// carries a request body, a quota, a key value or a token. These lines go to
// the standard output of the pod only: they are not the audit journal.
func logWrite(o Options, r *http.Request, action, tenant, object string) {
	id, _ := auth.IdentityFrom(r.Context())
	o.Log.Info("write", "action", action, "tenant", tenant, "object", object,
		"subject", id.Subject, "username", id.Username)
}
