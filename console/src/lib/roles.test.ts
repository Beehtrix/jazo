// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import { describe, expect, it } from "vitest";

import type { Me } from "@/api/client";

import { can, hasAnyRole, type Action } from "./roles";

const personas: Record<string, Me> = {
  admin: { subject: "admin", username: "admin", platformAdmin: true, tenants: [] },
  "chef-a": { subject: "chef-a", username: "chef-a", platformAdmin: false, tenants: [{ name: "equipe-a", role: "tenant-admin" }] },
  "lecteur-a": { subject: "lecteur-a", username: "lecteur-a", platformAdmin: false, tenants: [{ name: "equipe-a", role: "viewer" }] },
  "sans-role": { subject: "sans-role", username: "sans-role", platformAdmin: false, tenants: [] },
};

// Each action: [admin, chef-a, lecteur-a, sans-role] on equipe-a, the matrix
// of internal/api/auth/authz.go.
const table: Record<Action, [boolean, boolean, boolean, boolean]> = {
  tenantWrite: [true, false, false, false],
  modelWrite: [true, false, false, false],
  keyWrite: [true, true, false, false],
  auditRead: [true, true, false, false],
  auditEndUser: [true, false, false, false],
  erasureRead: [true, false, false, false],
  platformMetrics: [true, false, false, false],
  dashboards: [true, false, false, false],
};

const order = ["admin", "chef-a", "lecteur-a", "sans-role"] as const;

describe("can", () => {
  for (const [action, row] of Object.entries(table) as [Action, boolean[]][]) {
    it(`${action} on equipe-a and anywhere`, () => {
      order.forEach((p, i) => {
        expect(can(personas[p]!, action, "equipe-a"), `${p} ${action} equipe-a`).toBe(row[i]);
        expect(can(personas[p]!, action), `${p} ${action}`).toBe(row[i]);
      });
    });
  }

  it("gives a tenant-admin nothing on another tenant", () => {
    for (const action of Object.keys(table) as Action[]) {
      expect(can(personas["chef-a"]!, action, "equipe-b"), action).toBe(false);
    }
    expect(can(personas.admin!, "keyWrite", "equipe-b")).toBe(true);
  });
});

describe("hasAnyRole", () => {
  it("is false only without any role", () => {
    expect(order.map((p) => hasAnyRole(personas[p]!))).toEqual([true, true, true, false]);
  });
});
