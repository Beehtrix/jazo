// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package auth

import (
	"strings"
	"testing"
)

func TestCan_matrix(t *testing.T) {
	const tn = "a"
	ids := []struct {
		role string
		id   Identity
	}{
		{"platform-admin", Identity{PlatformAdmin: true}},
		{"tenant-admin", Identity{Admin: map[string]bool{tn: true}}},
		{"viewer", Identity{Viewer: map[string]bool{tn: true}}},
		{"admin-of-other", Identity{Admin: map[string]bool{"b": true}}},
		{"viewer-of-other", Identity{Viewer: map[string]bool{"b": true}}},
		{"roleless", Identity{}},
	}
	// want[action] lists the roles allowed, in the order of ids above.
	type row struct{ pa, admin, viewer, adminOther, viewerOther, none bool }
	want := map[Action]row{
		Authenticated:       {true, true, true, true, true, true},
		TenantRead:          {true, true, true, false, false, false},
		ModelRead:           {true, true, true, false, false, false},
		KeyRead:             {true, true, true, false, false, false},
		TenantMetricsRead:   {true, true, true, false, false, false},
		CatalogRead:         {true, true, true, false, false, false},
		KeyWrite:            {true, true, false, false, false, false},
		AuditRead:           {true, true, false, false, false, false},
		AuditReadEndUser:    {true, false, false, false, false, false},
		ErasureRead:         {true, false, false, false, false, false},
		TenantWrite:         {true, false, false, false, false, false},
		ModelWrite:          {true, false, false, false, false, false},
		PlatformMetricsRead: {true, false, false, false, false, false},
	}
	// Every declared action must have a decided row: adding one to the const
	// block without adding it here (and to the matrix) fails this test.
	for a := Action(1); a < actionEnd; a++ {
		if _, ok := want[a]; !ok {
			t.Errorf("action %d has no row in the test matrix", a)
		}
	}
	if len(want) != int(actionEnd)-1 {
		t.Errorf("matrix has %d rows for %d actions", len(want), actionEnd-1)
	}
	for a, r := range want {
		got := []bool{r.pa, r.admin, r.viewer, r.adminOther, r.viewerOther, r.none}
		for i, c := range ids {
			if can := Can(c.id, a, tn); can != got[i] {
				t.Errorf("Can(%s, %s, %q) = %v, want %v", c.role, a, tn, can, got[i])
			}
			// CanAnywhere: a role in any tenant counts, so the other tenant's
			// roles behave like the tenant's own; a role-less identity has no
			// tenant to try (Authenticated is decided before, by the middleware).
			anywhere := got[i]
			switch c.role {
			case "admin-of-other":
				anywhere = r.admin
			case "viewer-of-other":
				anywhere = r.viewer
			}
			if can := CanAnywhere(c.id, a); can != (anywhere && c.role != "roleless") {
				t.Errorf("CanAnywhere(%s, %s) = %v, want %v", c.role, a, can, anywhere && c.role != "roleless")
			}
		}
	}
}

func TestCan_denyByDefault(t *testing.T) {
	pa := Identity{PlatformAdmin: true}
	for _, a := range []Action{0, -1, actionEnd, actionEnd + 7} {
		if Can(pa, a, "a") || Can(pa, a, "") {
			t.Errorf("unknown action %d allowed to a platform admin", a)
		}
	}
	// A tenant-scoped action without a tenant is for platform admins only.
	admin := Identity{Admin: map[string]bool{"a": true}, Viewer: map[string]bool{"b": true}}
	for _, a := range []Action{TenantRead, ModelRead, KeyRead, KeyWrite, AuditRead, TenantMetricsRead, CatalogRead} {
		if Can(admin, a, "") {
			t.Errorf("%s with no tenant allowed to a tenant admin", a)
		}
		if !Can(pa, a, "") {
			t.Errorf("%s with no tenant refused to a platform admin", a)
		}
	}
	// Nil maps must not panic.
	if Can(Identity{}, TenantRead, "a") {
		t.Error("role-less identity allowed")
	}
	// Every action has a name (used in logs and test messages).
	for a := Action(1); a < actionEnd; a++ {
		if strings.HasPrefix(a.String(), "Action(") {
			t.Errorf("action %d has no name", a)
		}
	}
}

func TestCanAnywhere_deniesByDefault(t *testing.T) {
	both := Identity{Admin: map[string]bool{"a": true}, Viewer: map[string]bool{"b": true}}
	if !CanAnywhere(both, KeyWrite) || CanAnywhere(both, TenantWrite) {
		t.Error("admin of a tenant: KeyWrite yes, TenantWrite no")
	}
	for _, a := range []Action{0, actionEnd} {
		if CanAnywhere(Identity{PlatformAdmin: true}, a) || CanAnywhere(both, a) {
			t.Errorf("unknown action %d allowed", a)
		}
	}
}
