// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// Package auth holds the identity, token verification and authorisation of
// jazo-api: who the caller is (Verifier), what role Keycloak groups give
// (RolesFromGroups) and what each role may do (Can).
package auth

import (
	"context"
	"errors"
	"sort"
)

// Identity is the verified caller of a request. Admin and Viewer are the
// tenants the caller administers or may only read; both are never nil for an
// Identity built by RolesFromGroups, and a nil map means "no tenant".
type Identity struct {
	Subject       string
	Username      string
	PlatformAdmin bool
	Admin         map[string]bool
	Viewer        map[string]bool
}

// Tenants lists, sorted, the tenants in which the caller has a role.
func (id Identity) Tenants() []string {
	set := map[string]bool{}
	for t := range id.Admin {
		set[t] = true
	}
	for t := range id.Viewer {
		set[t] = true
	}
	out := make([]string, 0, len(set))
	for t := range set {
		out = append(out, t)
	}
	sort.Strings(out)
	return out
}

// RoleIn is the role of the caller in tenant: "tenant-admin", "viewer", or ""
// for none. Platform administration is not a tenant role (see PlatformAdmin).
func (id Identity) RoleIn(tenant string) string {
	switch {
	case id.Admin[tenant]:
		return "tenant-admin"
	case id.Viewer[tenant]:
		return "viewer"
	}
	return ""
}

// Verifier turns the bearer token of a request into an Identity. Any error
// means the token is refused (401); the error text is logged, never sent to
// the client, and never contains the token.
type Verifier interface {
	Verify(ctx context.Context, token string) (Identity, error)
}

type identityKey struct{}

// WithIdentity returns ctx carrying id.
func WithIdentity(ctx context.Context, id Identity) context.Context {
	return context.WithValue(ctx, identityKey{}, id)
}

// IdentityFrom returns the caller set by the authentication middleware.
func IdentityFrom(ctx context.Context) (Identity, bool) {
	id, ok := ctx.Value(identityKey{}).(Identity)
	return id, ok
}

// ErrDenied is returned by DenyAll.
var ErrDenied = errors.New("token refused")

// DenyAll is the Verifier that refuses every token: the safe fallback of a
// handler built without a verifier (main never uses it).
var DenyAll Verifier = denyAll{}

type denyAll struct{}

func (denyAll) Verify(context.Context, string) (Identity, error) { return Identity{}, ErrDenied }
