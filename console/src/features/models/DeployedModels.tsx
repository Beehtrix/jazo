// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

"use client";

import { DataTable, type Column } from "@/components/DataTable";
import { Truncate } from "@/components/Truncate";

import { gpuText, modelPhaseText, replicasText, type Model } from "./format";

type Props = {
  caption: string;
  models: Model[];
  // canRemove: the caller may remove models (modelWrite); an instance the
  // platform's Flux applies (managed) is never removable (the API refuses).
  canRemove: boolean;
  onRemove: (m: Model, opener: HTMLButtonElement) => void;
  empty?: string;
};

// DeployedModels lists instances (shared, or dedicated to a tenant): the
// name callers use, the phase, the ready replicas, a contested alias.
export function DeployedModels({ caption, models, canRemove, onRemove, empty = "Aucun modèle." }: Props) {
  const columns: Column<Model>[] = [
    { key: "name", header: "Instance", cell: (m) => <span className="font-mono"><Truncate text={m.name} max={63} /></span> },
    { key: "served", header: "Nom d'appel", cell: (m) => <span className="font-mono"><Truncate text={m.servedName} max={127} /></span> },
    { key: "model", header: "Modèle du catalogue", cell: (m) => <Truncate text={m.model} max={80} /> },
    { key: "phase", header: "Phase", cell: (m) => <Truncate text={modelPhaseText(m.phase)} max={40} /> },
    { key: "replicas", header: "Répliques prêtes", cell: (m) => replicasText(m.replicas), className: "text-right" },
    { key: "gpu", header: "GPU par réplique", cell: (m) => <Truncate text={gpuText(m.gpu)} max={20} /> },
    {
      key: "aliases",
      header: "Alias",
      cell: (m) => (
        <>
          {m.aliases.map((a) => (
            <span key={a} className="mr-2 inline-block font-mono">
              <Truncate text={a} max={63} />
            </span>
          ))}
          {m.aliasConflict ? <span className="block font-medium text-red-800">conflit d&apos;alias</span> : null}
        </>
      ),
    },
    {
      key: "action",
      header: "Action",
      cell: (m) =>
        m.managed ? (
          <span className="text-slate-600">géré par la plateforme</span>
        ) : canRemove ? (
          <button
            type="button"
            aria-label={`Retirer ${m.name}`}
            onClick={(ev) => onRemove(m, ev.currentTarget)}
            className="rounded border border-red-300 bg-white px-2 py-1 text-red-800 hover:bg-red-50"
          >
            Retirer
          </button>
        ) : null,
    },
  ];
  return <DataTable caption={caption} columns={columns} rows={models} rowKey={(m) => `${m.tenant}/${m.name}`} empty={empty} />;
}
