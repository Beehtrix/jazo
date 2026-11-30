// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// The periods of the journal: the API refuses more than 30 days (it bounds
// the cost of a query in Loki), so the console offers nothing longer.

export type PeriodId = "1h" | "24h" | "7d" | "30d";

const HOUR = 3600 * 1000;

export const MAX_PERIOD_MS = 30 * 24 * HOUR;

export const periods: { id: PeriodId; label: string; ms: number }[] = [
  { id: "1h", label: "1 h", ms: HOUR },
  { id: "24h", label: "24 h", ms: 24 * HOUR },
  { id: "7d", label: "7 jours", ms: 7 * 24 * HOUR },
  { id: "30d", label: "30 jours", ms: MAX_PERIOD_MS },
];

// rfc3339 writes t (a whole second), in UTC.
function rfc3339(t: number): string {
  return new Date(t).toISOString().replace(/\.\d{3}Z$/, "Z");
}

// periodRange gives since and until of the period ending at at, rounded up
// to the second (an entry of the last fraction of a second stays in), both
// from the same clock, so that the length sent is the one chosen, whatever
// the clock of the API; an unknown period is one hour.
export function periodRange(id: PeriodId, at: number): { since: string; until: string } {
  const ms = Math.min(periods.find((p) => p.id === id)?.ms ?? HOUR, MAX_PERIOD_MS);
  const until = Math.ceil(at / 1000) * 1000;
  return { since: rfc3339(until - ms), until: rfc3339(until) };
}
