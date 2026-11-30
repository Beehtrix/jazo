// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

"use client";

import { useState } from "react";

import { useApi } from "@/api/hooks";
import { useAuth } from "@/auth/AuthProvider";
import { EquivalentCommand } from "@/components/EquivalentCommand";
import { ErrorBanner } from "@/components/ErrorBanner";
import { NotFound } from "@/components/NotFound";
import type { TenantListAnswer } from "@/features/tenants/format";
import { can } from "@/lib/roles";

import { AuditFilters } from "./AuditFilters";
import { AuditTable, type AuditEntry } from "./AuditTable";
import { Erasures, type Erasure } from "./Erasures";
import { ALL_TENANTS, auditCommand, auditPath, defaultFilters, type AuditFilterValues } from "./query";

// Applied: the filters the journal was read with, and the end of its period
// (the time of the first display, then of each « Actualiser »).
type Applied = { filters: AuditFilterValues; at: number };

// AuditScreen is the screen « Journal d'audit », for a tenant administrator
// (her tenants, without end_user) and the platform administrator (every
// tenant, the calls without a team, end_user, and the erasure requests,
// read-only). The journal is read on first display and on « Actualiser »
// only: no polling (each read is a query in Loki).
export function AuditScreen() {
  const { me } = useAuth();
  if (!me || !can(me, "auditRead")) {
    return <NotFound />;
  }
  return <Journal platform={me.platformAdmin} />;
}

function Journal({ platform }: { platform: boolean }) {
  const { me } = useAuth();
  const list = useApi<TenantListAnswer>("/api/v1/tenants");
  // The tenants whose journal the caller reads: all of them for the platform
  // administrator, those she administers for anyone else (a viewer of a
  // tenant does not read its journal).
  const tenants = (list.data?.tenants ?? []).map((t) => t.name).filter((n) => me !== undefined && can(me, "auditRead", n));
  const [openedAt] = useState(() => Date.now());
  const [applied, setApplied] = useState<Applied | null>(() => (platform ? { filters: defaultFilters(ALL_TENANTS), at: openedAt } : null));
  // A tenant administrator reads her first tenant once the list is known.
  const first = tenants[0];
  if (applied === null && first !== undefined) {
    setApplied({ filters: defaultFilters(first), at: openedAt });
  }

  const journal = useApi<{ entries: AuditEntry[] }>(applied && me ? auditPath(me, applied.filters, applied.at) : null);
  const erasable = me !== undefined && can(me, "erasureRead");
  const erasures = useApi<{ erasures: Erasure[] }>(erasable ? "/api/v1/audit/erasures" : null);

  const apply = (filters: AuditFilterValues) => {
    setApplied({ filters, at: Date.now() });
    // The same path (the same filters within the same second) is read again.
    journal.reload();
    erasures.reload();
  };
  const passing = (e: { status: number }) => e.status === 0 || e.status >= 500;

  return (
    <>
      <h1 className="text-2xl font-semibold">Journal d&apos;audit</h1>
      <p className="mt-1 text-sm text-slate-700">
        Les appels à la passerelle : qui a appelé quel modèle, quand, avec quel résultat. Jamais le contenu des requêtes ni des réponses.
      </p>
      {list.error ? <ErrorBanner error={list.error} onRetry={list.reload} /> : null}
      {applied ? (
        <AuditFilters platform={platform} tenants={tenants} initial={applied.filters} onApply={apply} />
      ) : list.loading ? (
        <p className="mt-4 text-sm text-slate-700">Lecture…</p>
      ) : !list.error ? (
        <p className="mt-4 text-sm text-slate-700">Aucun locataire.</p>
      ) : null}
      {journal.error ? <ErrorBanner error={journal.error} onRetry={passing(journal.error) ? journal.reload : undefined} /> : null}
      <div className="mt-4">
        {journal.data ? (
          <AuditTable entries={journal.data.entries} showEndUser={me !== undefined && can(me, "auditEndUser")} />
        ) : journal.loading ? (
          <p className="text-sm text-slate-700">Lecture…</p>
        ) : null}
      </div>
      {/* The command of the read shown (the filters applied), not of the form being filled. */}
      {applied && me ? <EquivalentCommand cli={auditCommand(me, applied.filters, applied.at)} /> : null}
      {erasable ? <Erasures erasures={erasures.data?.erasures} error={erasures.error} loading={erasures.loading} onRetry={erasures.reload} /> : null}
    </>
  );
}
