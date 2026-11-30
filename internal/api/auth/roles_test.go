// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package auth

import (
	"reflect"
	"sort"
	"testing"

	"jazo.ai/platform/internal/operator/tenant"
)

func keys(m map[string]bool) []string {
	out := []string{}
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func TestRolesFromGroups(t *testing.T) {
	tests := []struct {
		name   string
		groups []string
		admin  bool
		admins []string
		views  []string
	}{
		{"platform admin", []string{"/platform-admins"}, true, []string{}, []string{}},
		{"tenant admin", []string{"/tenants/a/a.admins"}, false, []string{"a"}, []string{}},
		{"tenant viewer", []string{"/tenants/a/a.viewers"}, false, []string{}, []string{"a"}},
		{"several", []string{"/tenants/b/b.viewers", "/tenants/a/a.admins", "/platform-admins"}, true, []string{"a"}, []string{"b"}},
		{"none", nil, false, []string{}, []string{}},
		{"parent group only", []string{"/tenants/a"}, false, []string{}, []string{}},
		{"parent group without slash", []string{"tenants/a"}, false, []string{}, []string{}},
		{"wrong leaf", []string{"/tenants/a/admins"}, false, []string{}, []string{}},
		{"leaf of another tenant", []string{"/tenants/a/b.admins"}, false, []string{}, []string{}},
		{"nested platform-admins", []string{"/x/platform-admins"}, false, []string{}, []string{}},
		{"platform-admins without slash", []string{"platform-admins"}, false, []string{}, []string{}},
		{"too deep", []string{"/tenants/a/a.admins/x"}, false, []string{}, []string{}},
		{"trailing slash", []string{"/tenants/a/a.admins/"}, false, []string{}, []string{}},
		{"platform-admins child", []string{"/platform-admins/x"}, false, []string{}, []string{}},
		{"uppercase tenant", []string{"/tenants/A/A.admins"}, false, []string{}, []string{}},
		{"reserved tenant name", []string{"/tenants/platform-admins/platform-admins.admins"}, false, []string{}, []string{}},
		{"empty tenant", []string{"/tenants//.admins"}, false, []string{}, []string{}},
		{"short names", []string{"short"}, false, []string{}, []string{}},
		{"empty", []string{""}, false, []string{}, []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pa, admin, viewer := RolesFromGroups(tt.groups)
			if pa != tt.admin || !reflect.DeepEqual(keys(admin), tt.admins) || !reflect.DeepEqual(keys(viewer), tt.views) {
				t.Errorf("RolesFromGroups(%q) = %v %v %v, want %v %v %v", tt.groups, pa, keys(admin), keys(viewer), tt.admin, tt.admins, tt.views)
			}
		})
	}
}

// TestRolesFromGroups_followsOperatorPaths keeps the parser in step with the
// operator, which creates the groups (test-only import: the API binary must
// not link the controller).
func TestRolesFromGroups_followsOperatorPaths(t *testing.T) {
	for _, name := range []string{"a", "default", "chat", "team-42"} {
		_, admin, viewer := RolesFromGroups([]string{"/" + tenant.AdminGroupPath(name)})
		if !admin[name] || len(admin) != 1 || len(viewer) != 0 {
			t.Errorf("%s: admin group not recognised: %v %v", name, admin, viewer)
		}
		_, admin, viewer = RolesFromGroups([]string{"/" + tenant.ViewerGroupPath(name)})
		if !viewer[name] || len(viewer) != 1 || len(admin) != 0 {
			t.Errorf("%s: viewer group not recognised: %v %v", name, admin, viewer)
		}
		// The tenant group itself (chat access) grants no role.
		if pa, a, v := RolesFromGroups([]string{"/" + tenant.GroupPath(name)}); pa || len(a) != 0 || len(v) != 0 {
			t.Errorf("%s: the tenant group grants a role", name)
		}
	}
}

func TestIdentity_Tenants(t *testing.T) {
	id := Identity{
		Admin:  map[string]bool{"b": true, "a": true},
		Viewer: map[string]bool{"c": true, "a": true},
	}
	if got := id.Tenants(); !reflect.DeepEqual(got, []string{"a", "b", "c"}) {
		t.Errorf("Tenants() = %v", got)
	}
	if got := (Identity{}).Tenants(); len(got) != 0 {
		t.Errorf("Tenants() of an empty identity = %v", got)
	}
	if id.RoleIn("a") != "tenant-admin" || id.RoleIn("c") != "viewer" || id.RoleIn("z") != "" {
		t.Errorf("RoleIn: %q %q %q", id.RoleIn("a"), id.RoleIn("c"), id.RoleIn("z"))
	}
}
