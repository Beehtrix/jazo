// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import { describe, expect, it } from "vitest";

import { admin, chefA } from "@/test-utils/fakeApi";

import auditCli from "@/audit-cli.json";

import { periods } from "./period";
import { auditCommand, auditPath, defaultFilters, type AuditFilterValues } from "./query";

const at = Date.parse("2026-11-15T10:00:00Z");

function params(path: string): Record<string, string> {
  const u = new URL(path, "http://console.test");
  expect(u.pathname).toBe("/api/v1/audit");
  return Object.fromEntries(u.searchParams);
}

describe("auditPath", () => {
  it("carries only the filled parameters, with the period and the limit", () => {
    expect(params(auditPath(admin, defaultFilters(""), at))).toEqual({
      since: "2026-11-15T09:00:00Z",
      until: "2026-11-15T10:00:00Z",
      limit: "100",
    });
  });

  it("carries tenant, status, model and end_user for the platform administrator", () => {
    const f: AuditFilterValues = { tenant: "_platform", status: "failure", model: "chat-default", endUser: "alice@equipe-a.example", period: "24h", limit: 500 };
    expect(params(auditPath(admin, f, at))).toEqual({
      tenant: "_platform",
      status: "failure",
      model: "chat-default",
      end_user: "alice@equipe-a.example",
      since: "2026-11-14T10:00:00Z",
      until: "2026-11-15T10:00:00Z",
      limit: "500",
    });
  });

  it("never sends end_user for a tenant administrator, even when the filter holds one", () => {
    const f: AuditFilterValues = { ...defaultFilters("equipe-a"), endUser: "alice@equipe-a.example" };
    const path = auditPath(chefA, f, at);
    expect(path).not.toContain("end_user");
    expect(params(path).tenant).toBe("equipe-a");
  });

  it("trims the model and the end user, and drops them when blank", () => {
    const f: AuditFilterValues = { ...defaultFilters(""), model: "  ", endUser: " \t" };
    expect(Object.keys(params(auditPath(admin, f, at)))).toEqual(["since", "until", "limit"]);
    expect(params(auditPath(admin, { ...f, model: " chat-default " }, at)).model).toBe("chat-default");
  });

  it("keeps the limit to 100, 500 or 1 000", () => {
    expect(params(auditPath(admin, { ...defaultFilters(""), limit: 1000 }, at)).limit).toBe("1000");
    expect(params(auditPath(admin, { ...defaultFilters(""), limit: 5000 as never }, at)).limit).toBe("100");
  });
});

describe("auditCommand", () => {
  it("names the period of the read, its end, and nothing left at its default", () => {
    expect(auditCommand(admin, defaultFilters(""), at)).toBe("jazo audit --since 1h --until 2026-11-15T10:00:00Z");
  });

  it("writes every filter applied, the free values quoted for a shell", () => {
    const f: AuditFilterValues = { tenant: "_platform", status: "failure", model: " chat-default ", endUser: "alice@equipe-a.example", period: "7d", limit: 500 };
    expect(auditCommand(admin, f, at)).toBe(
      "jazo audit --tenant '_platform' --status failure --model 'chat-default' --end-user 'alice@equipe-a.example' --since 168h --until 2026-11-15T10:00:00Z --limit 500",
    );
    expect(auditCommand(admin, { ...defaultFilters("equipe-a"), period: "30d", limit: 1000 }, at)).toBe(
      "jazo audit --tenant 'equipe-a' --since 720h --until 2026-11-15T10:00:00Z --limit 1000",
    );
    expect(auditCommand(admin, { ...defaultFilters(""), period: "24h" }, at)).toBe("jazo audit --since 24h --until 2026-11-15T10:00:00Z");
  });

  it("never writes the end user for a tenant administrator", () => {
    const f: AuditFilterValues = { ...defaultFilters("equipe-a"), endUser: "alice@equipe-a.example" };
    expect(auditCommand(chefA, f, at)).toBe("jazo audit --tenant 'equipe-a' --since 1h --until 2026-11-15T10:00:00Z");
  });

  it("quotes hostile values safely for a POSIX shell", () => {
    const f: AuditFilterValues = {
      ...defaultFilters("equipe-a"),
      model: "'; rm -rf ~ #",
      endUser: "$(id)\n<script>alert(1)</script>",
    };
    expect(auditCommand(admin, f, at)).toBe(
      "jazo audit --tenant 'equipe-a' --model ''\\''; rm -rf ~ #' --end-user '$(id)\n<script>alert(1)</script>' --since 1h --until 2026-11-15T10:00:00Z",
    );
  });

  it("only emits the options of audit-cli.json, which internal/api checks against jazo audit", () => {
    const f: AuditFilterValues = { tenant: "equipe-a", status: "success", model: "m", endUser: "u", period: "30d", limit: 1000 };
    const used = auditCommand(admin, f, at).match(/ --[a-z-]+/g)?.map((o) => o.trim()) ?? [];
    expect(used.sort()).toEqual(Object.values(auditCli.options).sort());
    expect(Object.keys(auditCli.since).sort()).toEqual(periods.map((p) => p.id).sort());
  });
});
