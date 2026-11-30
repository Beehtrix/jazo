// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

"use client";

import type { paths } from "@/api/schema";
import { useApi } from "@/api/hooks";
import { DataTable, type Column } from "@/components/DataTable";
import { ErrorBanner } from "@/components/ErrorBanner";
import { Truncate } from "@/components/Truncate";
import { formatAmount, formatDecimal, formatInteger } from "@/lib/format";
import { usePolling } from "@/lib/usePolling";

import { tokenQuotaText, type Tenant, type TenantListAnswer } from "../tenants/format";

import { phaseLabel } from "./phases";
import { QuotaBar, quotaPercent } from "./QuotaBar";
import { Stat } from "./Stat";
import { useRefresh } from "./useRefresh";

type MetricsOverview = paths["/api/v1/metrics/overview"]["get"]["responses"]["200"]["content"]["application/json"];

const columns: Column<Tenant>[] = [
  { key: "name", header: "Locataire", cell: (t) => <span className="font-mono">{t.name}</span> },
  { key: "displayName", header: "Nom affiché", cell: (t) => <Truncate text={t.displayName} max={60} /> },
  { key: "tokens", header: "Jetons du mois", cell: (t) => formatInteger(t.usage.tokens), className: "text-right" },
  { key: "quota", header: "Quota mensuel", cell: (t) => tokenQuotaText(t.tokenQuotaPerMonth), className: "text-right" },
  {
    key: "share",
    header: "Consommation",
    cell: (t) => {
      const p = quotaPercent(t.usage.tokens, t.tokenQuotaPerMonth, t.quotaExceeded);
      return p === null ? "" : <QuotaBar tenant={t.name} percent={p} exceeded={t.quotaExceeded} />;
    },
  },
];

function Figures({ m }: { m: MetricsOverview }) {
  const phases = Object.entries(m.modelsByPhase).sort(([a], [b]) => a.localeCompare(b));
  return (
    <div className="mt-4 grid grid-cols-1 gap-3 md:grid-cols-3 xl:grid-cols-5">
      <Stat label="Coût horaire">{formatAmount(m.costPerHour, m.currency)} par heure</Stat>
      <Stat label="GPU alloués">{formatDecimal(m.gpuAllocated)}</Stat>
      <Stat label="Jetons par heure">{formatInteger(m.tokensPerHour)}</Stat>
      <Stat label="Part non attribuée">
        {formatAmount(m.unattributedCostPerHour, m.currency)} par heure, {formatDecimal(m.unattributedGpu)} GPU
      </Stat>
      <Stat label="Modèles par phase">
        {phases.length === 0 ? (
          "aucun"
        ) : (
          <ul className="text-base">
            {phases.map(([phase, n]) => (
              <li key={phase}>
                <Truncate text={`${phaseLabel(phase)} : ${formatInteger(n)}`} max={60} />
              </li>
            ))}
          </ul>
        )}
      </Stat>
    </div>
  );
}

// PlatformOverview is the overview of the platform administrator: the totals
// of Prometheus (a banner when it is down) and the tenants with their
// consumption, read from Kubernetes, which stay shown either way.
export function PlatformOverview({ round }: { round: number }) {
  const metrics = useApi<MetricsOverview>("/api/v1/metrics/overview");
  const list = useApi<TenantListAnswer>("/api/v1/tenants");
  useRefresh(round, metrics.reload, list.reload);
  const tenants = list.data?.tenants ?? [];
  usePolling(tenants.some((t) => !t.ready), list);
  return (
    <>
      {metrics.error ? <ErrorBanner error={metrics.error} onRetry={metrics.reload} /> : null}
      {metrics.data ? <Figures m={metrics.data} /> : metrics.loading ? <p className="mt-4 text-sm text-slate-700">Lecture des métriques…</p> : null}
      <h2 className="mt-8 text-lg font-medium">Consommation des locataires</h2>
      {list.error ? <ErrorBanner error={list.error} onRetry={list.reload} /> : null}
      <div className="mt-2">
        {list.data ? <DataTable caption="Consommation des locataires" columns={columns} rows={tenants} rowKey={(t) => t.name} empty="Aucun locataire." /> : null}
      </div>
    </>
  );
}
