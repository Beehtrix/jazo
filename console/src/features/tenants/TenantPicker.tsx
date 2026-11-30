// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

"use client";

import { useState } from "react";

import type { ApiError } from "@/api/errors";
import { useApi } from "@/api/hooks";
import { ErrorBanner } from "@/components/ErrorBanner";
import { Field } from "@/components/Field";

import type { Tenant, TenantListAnswer } from "./format";

export type TenantChoice = {
  tenants: Tenant[];
  // selected: the tenant chosen (the first one until the person chooses),
  // null when the caller has none or the list is not read yet.
  selected: Tenant | null;
  select: (name: string) => void;
  loading: boolean;
  error?: ApiError;
  reload: () => void;
};

// useTenantChoice reads the tenants of the caller (GET /tenants: all of them
// for the platform administrator, those of her roles otherwise) and keeps
// the one chosen, in the state of the screen only.
export function useTenantChoice(): TenantChoice {
  const r = useApi<TenantListAnswer>("/api/v1/tenants");
  const [chosen, setChosen] = useState<string | null>(null);
  const tenants = r.data?.tenants ?? [];
  const selected = tenants.find((t) => t.name === chosen) ?? tenants[0] ?? null;
  return { tenants, selected, select: setChosen, loading: r.loading, error: r.error, reload: r.reload };
}

// TenantPicker is the « Locataire » list of a screen that shows one tenant
// at a time (its keys, its dedicated models).
export function TenantPicker({ choice }: { choice: TenantChoice }) {
  return (
    <div className="mt-4">
      {choice.error ? <ErrorBanner error={choice.error} onRetry={choice.reload} /> : null}
      {choice.tenants.length > 0 ? (
        <Field label="Locataire">
          {(p) => (
            <select
              {...p}
              value={choice.selected?.name ?? ""}
              onChange={(e) => choice.select(e.target.value)}
              className="mt-1 w-full max-w-xs rounded border border-slate-300 bg-white px-2 py-1"
            >
              {choice.tenants.map((t) => (
                <option key={t.name} value={t.name}>
                  {t.name}
                </option>
              ))}
            </select>
          )}
        </Field>
      ) : choice.loading ? (
        <p className="text-sm text-slate-700">Lecture…</p>
      ) : !choice.error ? (
        <p className="text-sm text-slate-700">Aucun locataire.</p>
      ) : null}
    </div>
  );
}
