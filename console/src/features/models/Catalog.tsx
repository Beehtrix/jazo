// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

"use client";

import { DataTable, type Column } from "@/components/DataTable";
import { Truncate } from "@/components/Truncate";

import { gpuMemoryText, runtimeText, taskText, type CatalogEntry } from "./format";

type Props = {
  entries: CatalogEntry[];
  // canDeploy: the caller may deploy (modelWrite); a gated entry is never
  // deployable (the API refuses it).
  canDeploy: boolean;
  onDeploy: (entry: CatalogEntry, opener: HTMLButtonElement) => void;
};

// Catalog lists the models of the catalogue, a « Déployer » button on each
// deployable entry for the platform administrator.
export function Catalog({ entries, canDeploy, onDeploy }: Props) {
  const columns: Column<CatalogEntry>[] = [
    { key: "name", header: "Nom", cell: (e) => <span className="font-mono"><Truncate text={e.name} max={80} /></span> },
    { key: "runtime", header: "Moteur", cell: (e) => <Truncate text={runtimeText(e.runtime)} max={40} /> },
    { key: "task", header: "Tâche", cell: (e) => <Truncate text={taskText(e.task)} max={40} /> },
    { key: "gpu", header: "Mémoire GPU minimale", cell: (e) => gpuMemoryText(e.minGpuMemoryGiB), className: "text-right" },
    { key: "license", header: "Licence", cell: (e) => <Truncate text={e.license} max={60} /> },
    {
      key: "deploy",
      header: "Déploiement",
      cell: (e) =>
        e.gated ? (
          <span className="text-amber-900">accès restreint</span>
        ) : canDeploy ? (
          <button
            type="button"
            aria-label={`Déployer ${e.name}`}
            onClick={(ev) => onDeploy(e, ev.currentTarget)}
            className="rounded bg-blue-700 px-2 py-1 text-white hover:bg-blue-800"
          >
            Déployer
          </button>
        ) : null,
    },
  ];
  return <DataTable caption="Catalogue" columns={columns} rows={entries} rowKey={(e) => e.name} empty="Catalogue vide." />;
}
