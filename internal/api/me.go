// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package api

import (
	"encoding/json"
	"net/http"

	"jazo.ai/platform/internal/api/auth"
)

type meTenant struct {
	Name string `json:"name"`
	Role string `json:"role"`
}

type meResponse struct {
	Subject       string     `json:"subject"`
	Username      string     `json:"username"`
	PlatformAdmin bool       `json:"platformAdmin"`
	Tenants       []meTenant `json:"tenants"`
}

// me answers GET /api/v1/me: who the token says the caller is and the roles
// its groups give. Any valid token may ask, role or not.
func me(Options) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, _ := auth.IdentityFrom(r.Context())
		out := meResponse{Subject: id.Subject, Username: id.Username, PlatformAdmin: id.PlatformAdmin, Tenants: []meTenant{}}
		for _, t := range id.Tenants() {
			out.Tenants = append(out.Tenants, meTenant{Name: t, Role: id.RoleIn(t)})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}
}
