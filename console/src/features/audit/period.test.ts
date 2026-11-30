// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import { describe, expect, it } from "vitest";

import { MAX_PERIOD_MS, periodRange, periods } from "./period";

const now = Date.parse("2026-11-15T10:00:00.789Z");

describe("periods", () => {
  it("offers 1 h, 24 h, 7 days and 30 days", () => {
    expect(periods.map((p) => p.label)).toEqual(["1 h", "24 h", "7 jours", "30 jours"]);
  });

  it("gives since and until as RFC 3339 dates of the same clock, rounded up to the second", () => {
    expect(periodRange("1h", now)).toEqual({ since: "2026-11-15T09:00:01Z", until: "2026-11-15T10:00:01Z" });
    expect(periodRange("24h", now)).toEqual({ since: "2026-11-14T10:00:01Z", until: "2026-11-15T10:00:01Z" });
    expect(periodRange("7d", now)).toEqual({ since: "2026-11-08T10:00:01Z", until: "2026-11-15T10:00:01Z" });
    expect(periodRange("30d", now)).toEqual({ since: "2026-10-16T10:00:01Z", until: "2026-11-15T10:00:01Z" });
    expect(periodRange("1h", Date.parse("2026-11-15T10:00:00Z")).until).toBe("2026-11-15T10:00:00Z");
  });

  it("never spans more than 30 days", () => {
    for (const p of periods) {
      const r = periodRange(p.id, now);
      expect(Date.parse(r.until) - Date.parse(r.since)).toBeLessThanOrEqual(MAX_PERIOD_MS);
      expect(p.ms).toBeLessThanOrEqual(MAX_PERIOD_MS);
    }
    expect(MAX_PERIOD_MS).toBe(30 * 24 * 3600 * 1000);
  });

  it("falls back to one hour for an unknown period", () => {
    expect(periodRange("365d" as never, now).since).toBe("2026-11-15T09:00:01Z");
  });
});
