// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

"use client";

import Link from "next/link";
import { useEffect, useRef, useState } from "react";

import { useApi } from "@/api/hooks";
import { useAuth } from "@/auth/AuthProvider";
import { DataTable, type Column } from "@/components/DataTable";
import { cliHint, EquivalentCommand } from "@/components/EquivalentCommand";
import { ErrorBanner } from "@/components/ErrorBanner";
import { Truncate } from "@/components/Truncate";
import { WriteResult } from "@/components/WriteResult";
import { formatInteger } from "@/lib/format";
import { can } from "@/lib/roles";
import { usePolling } from "@/lib/usePolling";

import { detailHref, NO_ALLOWED_MODELS, readyText, tokenQuotaText, type Tenant, type TenantListAnswer, type TenantWrite } from "./format";
import { TenantForm } from "./TenantForm";

const columns: Column<Tenant>[] = [
  {
    key: "name",
    header: "Nom",
    cell: (t) => (
      <Link href={detailHref(t.name)} className="font-mono text-blue-700 underline">
        {t.name}
      </Link>
    ),
  },
  { key: "displayName", header: "Nom affiché", cell: (t) => <Truncate text={t.displayName} max={80} /> },
  { key: "ready", header: "État", cell: readyText },
  { key: "tokens", header: "Jetons du mois", cell: (t) => formatInteger(t.usage.tokens), className: "text-right" },
  { key: "quota", header: "Quota mensuel", cell: (t) => tokenQuotaText(t.tokenQuotaPerMonth), className: "text-right" },
  { key: "exceeded", header: "Quota", cell: (t) => (t.quotaExceeded ? <span className="font-medium text-red-800">quota dépassé</span> : "") },
];

// TenantList is the screen « Locataires »: the tenants the caller sees (the
// API filters them), the creation for the platform administrator; the list
// is read again after a creation, and every 5 s while one is being prepared.
export function TenantList() {
  const { me } = useAuth();
  const list = useApi<TenantListAnswer>("/api/v1/tenants");
  const [creating, setCreating] = useState(false);
  const [done, setDone] = useState<{ message: string; cli?: string } | null>(null);
  // refocus: the form closed (cancel or creation), « Créer un locataire »
  // gets the focus back.
  const [refocus, setRefocus] = useState(0);
  const createButton = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    if (refocus > 0) {
      createButton.current?.focus();
    }
  }, [refocus]);
  const writer = me ? can(me, "tenantWrite") : false;
  const tenants = list.data?.tenants ?? [];
  usePolling(tenants.some((t) => !t.ready), list);

  const close = () => {
    setCreating(false);
    setRefocus((n) => n + 1);
  };
  const created = (r: TenantWrite) => {
    const noModel = r.tenant.allowedModels.length === 0 ? ` ${NO_ALLOWED_MODELS}` : "";
    setDone({ message: `Locataire « ${r.tenant.name} » créé.${noModel}`, cli: r.equivalent.cli });
    close();
    list.reload();
  };

  return (
    <>
      <div className="flex items-center justify-between gap-4">
        <h1 className="text-2xl font-semibold">Locataires</h1>
        {writer && !creating ? (
          <button
            ref={createButton}
            type="button"
            onClick={() => {
              setDone(null);
              setCreating(true);
            }}
            className="rounded bg-blue-700 px-3 py-1 text-white hover:bg-blue-800"
          >
            Créer un locataire
          </button>
        ) : null}
      </div>
      {writer && creating ? <TenantForm mode="create" onDone={created} onCancel={close} /> : null}
      {done ? <WriteResult message={done.message} cli={done.cli} /> : null}
      {list.error ? <ErrorBanner error={list.error} onRetry={list.reload} /> : null}
      <div className="mt-4">
        {list.data ? (
          <DataTable caption="Locataires" columns={columns} rows={tenants} rowKey={(t) => t.name} empty="Aucun locataire." />
        ) : list.loading ? (
          <p className="text-sm text-slate-700">Lecture…</p>
        ) : null}
      </div>
      <EquivalentCommand cli={cliHint("tenants")} />
    </>
  );
}
