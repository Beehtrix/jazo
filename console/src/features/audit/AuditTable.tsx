// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import type { components } from "@/api/schema";
import { DataTable, type Column } from "@/components/DataTable";
import { Truncate } from "@/components/Truncate";
import { formatDateTime, formatInteger } from "@/lib/format";

import { PLATFORM_LABEL, PLATFORM_TENANT } from "./query";

export type AuditEntry = components["schemas"]["AuditEntry"];

// MAX_SHOWN cuts every free-text value of an entry: any caller of the
// gateway writes them (key alias, model, error code, end user).
const MAX_SHOWN = 80;

const NONE = "—";

function text(v: string | undefined) {
  return v ? <Truncate text={v} max={MAX_SHOWN} /> : NONE;
}

export function tenantText(tenant: string): string {
  return tenant === PLATFORM_TENANT ? PLATFORM_LABEL : tenant;
}

function count(n: number): string {
  return `${formatInteger(n)} ${n > 1 ? "entrées" : "entrée"}, les plus récentes d'abord.`;
}

// AuditTable is the table of the journal entries, as the API returns them;
// the column « Utilisateur final » for the platform administrator only
// (showEndUser): the API sends end_user to nobody else, and the console
// would not show it either.
export function AuditTable({ entries, showEndUser }: { entries: AuditEntry[]; showEndUser: boolean }) {
  const columns: Column<AuditEntry>[] = [
    { key: "time", header: "Heure", cell: (e) => <Truncate text={formatDateTime(e.time)} max={40} />, className: "whitespace-nowrap" },
    { key: "tenant", header: "Locataire", cell: (e) => text(tenantText(e.tenant)) },
    { key: "key", header: "Clé", cell: (e) => <span className="font-mono">{text(e.key)}</span> },
    { key: "model", header: "Modèle demandé", cell: (e) => text(e.model) },
    { key: "served", header: "Modèle servi", cell: (e) => text(e.served_model) },
    {
      key: "tokens",
      header: "Jetons (entrée / sortie)",
      cell: (e) => `${formatInteger(e.prompt_tokens)} / ${formatInteger(e.completion_tokens)}`,
      className: "whitespace-nowrap",
    },
    { key: "latency", header: "Latence", cell: (e) => `${formatInteger(e.latency_ms)} ms`, className: "whitespace-nowrap" },
    { key: "status", header: "Statut", cell: (e) => (e.status === "success" ? "Succès" : e.status === "failure" ? "Échec" : text(e.status)) },
    { key: "error", header: "Code d'erreur", cell: (e) => text(e.error_code) },
  ];
  const position = new Map(entries.map((e, i) => [e, i]));
  if (showEndUser) {
    columns.push({ key: "endUser", header: "Utilisateur final", cell: (e) => text(e.end_user) });
  }
  return (
    <>
      <p className="mb-2 text-sm text-slate-700">{count(entries.length)}</p>
      <DataTable
        caption="Journal d'audit"
        columns={columns}
        rows={entries}
        // Two entries may share an id (Loki keeps what the gateway wrote):
        // the position keeps the keys distinct.
        rowKey={(e) => `${position.get(e) ?? ""}\u0000${e.id}`}
        empty="Aucune entrée sur la période."
      />
    </>
  );
}
