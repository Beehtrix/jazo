// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// The query string of GET /api/v1/audit, from the filters of the screen:
// only the filled parameters, end_user for the platform administrator only
// (the API answers 403 to anyone else who sends it, even empty).
import type { Me } from "@/api/client";
import auditCli from "@/audit-cli.json";
import { shq } from "@/components/EquivalentCommand";
import { can } from "@/lib/roles";

import { periodRange, type PeriodId } from "./period";

export const limits = [100, 500, 1000] as const;
export type Limit = (typeof limits)[number];

export type AuditFilterValues = {
  // tenant: "" for every tenant (platform administrator only), "_platform"
  // for the calls without a team, or a tenant.
  tenant: string;
  status: "" | "success" | "failure";
  model: string;
  endUser: string;
  period: PeriodId;
  limit: Limit;
};

export const ALL_TENANTS = "";
export const PLATFORM_TENANT = "_platform";
// PLATFORM_LABEL names PLATFORM_TENANT everywhere on the screen (filter,
// table, erasure requests).
export const PLATFORM_LABEL = "Appels sans équipe";

export function defaultFilters(tenant: string): AuditFilterValues {
  return { tenant, status: "", model: "", endUser: "", period: "1h", limit: 100 };
}

// auditPath is the path to read for f, the period ending at at.
export function auditPath(me: Me, f: AuditFilterValues, at: number): string {
  const q = new URLSearchParams();
  if (f.tenant !== ALL_TENANTS) {
    q.set("tenant", f.tenant);
  }
  if (f.status !== "") {
    q.set("status", f.status);
  }
  const model = f.model.trim();
  if (model !== "") {
    q.set("model", model);
  }
  const endUser = f.endUser.trim();
  if (endUser !== "" && can(me, "auditEndUser")) {
    q.set("end_user", endUser);
  }
  const { since, until } = periodRange(f.period, at);
  q.set("since", since);
  q.set("until", until);
  q.set("limit", String(limitOf(f)));
  return `/api/v1/audit?${q.toString()}`;
}

function limitOf(f: AuditFilterValues): Limit {
  return (limits as readonly number[]).includes(f.limit) ? f.limit : 100;
}

// auditCommand is the `jazo audit` command that reads what auditPath reads
// (same filters, same period ending at at), built from the options of
// audit-cli.json only, which internal/api checks against the real command
// (TestAuditCommand_parseWithCobra). Free values are quoted for a POSIX shell;
// the end user only for the platform administrator, as in auditPath; the
// limit only when it is not the default of the CLI.
export function auditCommand(me: Me, f: AuditFilterValues, at: number): string {
  const o = auditCli.options;
  const words = [auditCli.command];
  if (f.tenant !== ALL_TENANTS) {
    words.push(o.tenant, shq(f.tenant));
  }
  if (f.status !== "" && auditCli.status.includes(f.status)) {
    words.push(o.status, f.status);
  }
  const model = f.model.trim();
  if (model !== "") {
    words.push(o.model, shq(model));
  }
  const endUser = f.endUser.trim();
  if (endUser !== "" && can(me, "auditEndUser")) {
    words.push(o.endUser, shq(endUser));
  }
  const { until } = periodRange(f.period, at);
  const since = (auditCli.since as Record<string, string>)[f.period] ?? auditCli.since["1h"];
  words.push(o.since, since, o.until, until);
  if (limitOf(f) !== auditCli.defaultLimit) {
    words.push(o.limit, String(limitOf(f)));
  }
  return words.join(" ");
}
