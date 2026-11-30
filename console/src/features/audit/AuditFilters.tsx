// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

"use client";

import { useState, type FormEvent } from "react";

import { Field } from "@/components/Field";
import { formatInteger } from "@/lib/format";

import { periods, type PeriodId } from "./period";
import { ALL_TENANTS, limits, PLATFORM_LABEL, PLATFORM_TENANT, type AuditFilterValues, type Limit } from "./query";

// MAX_END_USER is the bound of the API on end_user (internal/audit, endUserRE:
// 1 to 254 characters).
const MAX_END_USER = 254;

const control = "mt-1 w-full rounded border border-slate-300 bg-white px-2 py-1";

// AuditFilters are the filters of the journal. Choosing a value reads
// nothing: « Actualiser » applies them (and reads the journal again).
// platform: the platform administrator, who reads every tenant (« Tous »),
// the calls without a team and the end users; anyone else chooses one of
// tenants, those she administers, and has no end-user field.
export function AuditFilters({
  platform,
  tenants,
  initial,
  onApply,
}: {
  platform: boolean;
  tenants: string[];
  initial: AuditFilterValues;
  onApply: (f: AuditFilterValues) => void;
}) {
  const [f, setF] = useState<AuditFilterValues>(initial);
  const set = (patch: Partial<AuditFilterValues>) => setF((prev) => ({ ...prev, ...patch }));
  const submit = (e: FormEvent) => {
    e.preventDefault();
    onApply(f);
  };
  return (
    <form onSubmit={submit} aria-label="Filtres du journal" className="mt-4 grid grid-cols-2 gap-x-4 md:grid-cols-3 xl:grid-cols-6">
      <Field label="Locataire">
        {(p) => (
          <select {...p} value={f.tenant} onChange={(e) => set({ tenant: e.target.value })} className={control}>
            {platform ? (
              <>
                <option value={ALL_TENANTS}>Tous</option>
                <option value={PLATFORM_TENANT}>{PLATFORM_LABEL}</option>
              </>
            ) : null}
            {tenants.map((t) => (
              <option key={t} value={t}>
                {t}
              </option>
            ))}
          </select>
        )}
      </Field>
      <Field label="Statut">
        {(p) => (
          <select {...p} value={f.status} onChange={(e) => set({ status: e.target.value as AuditFilterValues["status"] })} className={control}>
            <option value="">Tous</option>
            <option value="success">Succès</option>
            <option value="failure">Échec</option>
          </select>
        )}
      </Field>
      <Field label="Modèle demandé">
        {(p) => <input {...p} type="text" value={f.model} maxLength={128} onChange={(e) => set({ model: e.target.value })} className={control} />}
      </Field>
      {platform ? (
        <Field label="Utilisateur final">
          {(p) => <input {...p} type="text" value={f.endUser} maxLength={MAX_END_USER} onChange={(e) => set({ endUser: e.target.value })} className={control} />}
        </Field>
      ) : null}
      <Field label="Période">
        {(p) => (
          <select {...p} value={f.period} onChange={(e) => set({ period: e.target.value as PeriodId })} className={control}>
            {periods.map((x) => (
              <option key={x.id} value={x.id}>
                {x.label}
              </option>
            ))}
          </select>
        )}
      </Field>
      <Field label="Nombre d'entrées">
        {(p) => (
          <select {...p} value={f.limit} onChange={(e) => set({ limit: Number(e.target.value) as Limit })} className={control}>
            {limits.map((n) => (
              <option key={n} value={n}>
                {formatInteger(n)}
              </option>
            ))}
          </select>
        )}
      </Field>
      <div className="col-span-full">
        <button type="submit" className="rounded bg-blue-700 px-3 py-1 text-white hover:bg-blue-800">
          Actualiser
        </button>
      </div>
    </form>
  );
}
