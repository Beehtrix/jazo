// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// What the console shows to whom, from GET /api/v1/me: the matrix of
// internal/api/auth/authz.go (D27, D28). A comfort only: the API decides, and
// its refusal is shown.
import type { Me } from "@/api/client";

export type Action =
  | "tenantWrite"
  | "modelWrite"
  | "keyWrite"
  | "auditRead"
  | "auditEndUser"
  | "erasureRead"
  | "platformMetrics"
  | "dashboards";

// The lowest role allowed: "admin" is the tenant-admin of the tenant (or a
// platform administrator), "platform" the platform administrators only.
const rules: Record<Action, "admin" | "platform"> = {
  tenantWrite: "platform",
  modelWrite: "platform",
  keyWrite: "admin",
  auditRead: "admin",
  auditEndUser: "platform",
  erasureRead: "platform",
  platformMetrics: "platform",
  // Grafana admits the platform administrators only (spec §3, D38).
  dashboards: "platform",
};

// can reports whether me may perform action on tenant; without a tenant, on
// at least one of its tenants (the entry of a screen).
export function can(me: Me, action: Action, tenant?: string): boolean {
  if (me.platformAdmin) {
    return true;
  }
  if (rules[action] === "platform") {
    return false;
  }
  return me.tenants.some((t) => t.role === "tenant-admin" && (tenant === undefined || t.name === tenant));
}

// hasAnyRole: a person without any role has nothing to do in the console.
export function hasAnyRole(me: Me): boolean {
  return me.platformAdmin || me.tenants.length > 0;
}
