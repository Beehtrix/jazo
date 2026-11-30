// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

"use client";

import { useId, type ReactNode } from "react";

import type { paths } from "@/api/schema";
import { useApi } from "@/api/hooks";
import { ErrorBanner } from "@/components/ErrorBanner";
import { formatAmount, formatDecimal, formatInteger } from "@/lib/format";

import type { TenantListAnswer } from "../tenants/format";

import { QuotaBar, quotaPercent } from "./QuotaBar";
import { useRefresh } from "./useRefresh";

type TenantMetrics = paths["/api/v1/tenants/{tenant}/metrics"]["get"]["responses"]["200"]["content"]["application/json"];

function NoQuota() {
  return <span className="text-slate-600">sans quota</span>;
}

function Line({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="flex justify-between gap-4 border-t border-slate-100 py-1 first:border-t-0">
      <dt className="text-slate-600">{label}</dt>
      <dd className="text-right">{children}</dd>
    </div>
  );
}

// TenantCard is the consumption of one tenant of the caller, from
// /tenants/{tenant}/metrics; a null quota is « sans quota ». « quota dépassé »
// comes from the tenant object (exceeded: its quotaExceeded, the condition of
// the operator that blocks the team, as on the other screens), the share of
// the bar from the metrics.
function TenantCard({ tenant, round, exceeded }: { tenant: string; round: number; exceeded: boolean }) {
  const id = useId();
  const m = useApi<TenantMetrics>(`/api/v1/tenants/${encodeURIComponent(tenant)}/metrics`);
  useRefresh(round, m.reload);
  const d = m.data;
  const tokenQuota = d && d.tokenQuota !== null && d.tokenQuota > 0 ? d.tokenQuota : null;
  const percent = d ? quotaPercent(d.tokensUsed, tokenQuota) : null;
  return (
    <section aria-labelledby={id} className="rounded border border-slate-200 bg-white p-4">
      <h2 id={id} className="font-mono text-lg font-medium">
        {tenant}
      </h2>
      {m.error ? <ErrorBanner error={m.error} onRetry={m.reload} /> : null}
      {d ? (
        <dl className="mt-2 text-sm">
          <Line label="Coût horaire">{formatAmount(d.costPerHour, d.currency)} par heure</Line>
          <Line label="GPU alloués">
            {formatDecimal(d.gpuAllocated)}
            {d.gpuQuota === null ? (
              <>
                {" "}
                (<NoQuota />)
              </>
            ) : (
              ` sur ${formatDecimal(d.gpuQuota)}`
            )}
          </Line>
          <Line label="Jetons par heure">{formatInteger(d.tokensPerHour)}</Line>
          <Line label="Jetons du mois">
            {formatInteger(d.tokensUsed)}
            {tokenQuota === null ? (
              <>
                {" "}
                (<NoQuota />)
              </>
            ) : (
              ` sur ${formatInteger(tokenQuota)}`
            )}
          </Line>
          {percent !== null || exceeded ? (
            <Line label="Part du quota">
              {percent !== null ? (
                <QuotaBar tenant={tenant} percent={percent} exceeded={exceeded} />
              ) : (
                <span className="font-medium text-red-800">quota dépassé</span>
              )}
            </Line>
          ) : null}
        </dl>
      ) : m.loading ? (
        <p className="mt-2 text-sm text-slate-700">Lecture…</p>
      ) : null}
    </section>
  );
}

// TeamOverview is the overview of a team role: one card per tenant of the
// caller (GET /api/v1/me), each read on its own, and one read of the tenants
// for their quotaExceeded (a failed read: the figures, without the mention).
export function TeamOverview({ tenants, round }: { tenants: string[]; round: number }) {
  const list = useApi<TenantListAnswer>("/api/v1/tenants");
  useRefresh(round, list.reload);
  // The one exception to keeping the last good data (useApi): « quota
  // dépassé » only ever comes from a successful, current read of the tenants;
  // after a failed one (whatever its status) the cards show their figures
  // without it.
  const current = list.error ? [] : (list.data?.tenants ?? []);
  const exceeded = new Set(current.filter((t) => t.quotaExceeded).map((t) => t.name));
  return (
    <div className="mt-4 grid grid-cols-1 gap-4 lg:grid-cols-2">
      {tenants.map((t) => (
        <TenantCard key={t} tenant={t} round={round} exceeded={exceeded.has(t)} />
      ))}
    </div>
  );
}
