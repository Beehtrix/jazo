// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import { formatPercent } from "@/lib/format";

// quotaPercent is the share of the quota used, 0 to 100 (100 once the quota
// is exceeded, as the operator says); null without a quota.
export function quotaPercent(used: number, quota: number | null, exceeded = false): number | null {
  if (quota === null || quota <= 0) {
    return null;
  }
  if (exceeded) {
    return 100;
  }
  return Math.min(100, Math.round((used * 100) / quota));
}

// QuotaBar shows the share of the token quota of tenant as a bar (a <meter>:
// no inline style under the CSP) and in figures, with « quota dépassé ».
export function QuotaBar({ tenant, percent, exceeded }: { tenant: string; percent: number; exceeded: boolean }) {
  return (
    <span className="inline-flex items-center gap-2">
      <meter min={0} max={100} low={80} high={99} optimum={0} value={percent} aria-label={`Part du quota de jetons du locataire ${tenant}`} className="w-28" />
      <span className="tabular-nums">{formatPercent(percent)}</span>
      {exceeded ? <span className="font-medium text-red-800">quota dépassé</span> : null}
    </span>
  );
}
