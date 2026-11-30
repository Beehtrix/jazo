// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import type { ApiError } from "@/api/errors";
import type { components } from "@/api/schema";
import hints from "@/cli-hints.json";
import { DataTable, type Column } from "@/components/DataTable";
import { cliHint, EquivalentCommand } from "@/components/EquivalentCommand";
import { ErrorBanner } from "@/components/ErrorBanner";
import { Truncate } from "@/components/Truncate";
import { formatDateTime, formatPercent } from "@/lib/format";

import { PLATFORM_LABEL, PLATFORM_TENANT } from "./query";

export type Erasure = components["schemas"]["Erasure"];

// The erase command, its tenant left for the administrator to write: the
// console never erases the journal (D30, D40).
export const ERASE_COMMAND = hints.erase.replaceAll("{tenant}", "<nom>");

// ORIGIN: `jazo audit erase` asks Loki to erase from the Unix epoch.
const ORIGIN = Date.parse("1970-01-01T00:00:00Z");

const completeRE = /^(\d{1,3})% Complete$/;

// erasureStatusText translates the status of Loki (received, processed,
// N% Complete, unknown); anything else is shown as is, cut.
export function erasureStatusText(status: string): string {
  switch (status) {
    case "received":
      return "Reçue";
    case "processed":
      return "Traitée";
    case "unknown":
      return "Inconnu";
  }
  const m = completeRE.exec(status);
  return m ? `En cours (${formatPercent(Number(m[1]))})` : status;
}

function tenantCell(tenant: string) {
  if (tenant === "") {
    return <span className="text-slate-600">demande hors de jazo audit erase</span>;
  }
  return tenant === PLATFORM_TENANT ? PLATFORM_LABEL : <Truncate text={tenant} max={64} />;
}

function periodText(e: Erasure): string {
  const to = formatDateTime(e.to);
  return Date.parse(e.from) === ORIGIN ? `jusqu'au ${to}` : `du ${formatDateTime(e.from)} au ${to}`;
}

const columns: Column<Erasure>[] = [
  { key: "tenant", header: "Locataire", cell: (e) => tenantCell(e.tenant) },
  { key: "period", header: "Période effacée", cell: (e) => <Truncate text={periodText(e)} max={80} /> },
  { key: "created", header: "Demandée le", cell: (e) => <Truncate text={formatDateTime(e.createdAt)} max={40} /> },
  { key: "status", header: "Statut", cell: (e) => <Truncate text={erasureStatusText(e.status)} max={40} /> },
];

// Erasures is the read-only list of the erasure requests Loki knows, for the
// platform administrator: no button, the command as text.
export function Erasures({ erasures, error, loading, onRetry }: { erasures?: Erasure[]; error?: ApiError; loading: boolean; onRetry: () => void }) {
  // Two requests may look alike: the position keeps the keys distinct.
  const position = new Map((erasures ?? []).map((e, i) => [e, i]));
  return (
    <section aria-labelledby="erasures-title" className="mt-8">
      <h2 id="erasures-title" className="text-lg font-semibold">
        Demandes d&apos;effacement
      </h2>
      <p className="mt-1 text-sm text-slate-700">
        La console n&apos;efface pas le journal. Pour effacer toutes les entrées d&apos;un locataire, un administrateur de la plateforme lance :{" "}
        <code className="font-mono">{ERASE_COMMAND}</code>
      </p>
      {error ? <ErrorBanner error={error} onRetry={onRetry} /> : null}
      <div className="mt-3">
        {erasures ? (
          <DataTable
            caption="Demandes d'effacement"
            columns={columns}
            rows={erasures}
            rowKey={(e) => String(position.get(e))}
            empty="Aucune demande d'effacement."
          />
        ) : loading ? (
          <p className="text-sm text-slate-700">Lecture…</p>
        ) : null}
      </div>
      <EquivalentCommand cli={cliHint("erasures")} />
    </section>
  );
}
