// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

"use client";

import { apiFetch } from "@/api/client";
import type { paths } from "@/api/schema";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { ErrorBanner } from "@/components/ErrorBanner";
import { useSubmit } from "@/lib/useSubmit";

export type TenantDeleted = paths["/api/v1/tenants/{tenant}"]["delete"]["responses"]["200"]["content"]["application/json"];

type Props = { name: string; open: boolean; onClose: () => void; onDeleted: (r: TenantDeleted) => void };

// DeleteTenantDialog asks for the name to be typed again, then deletes the
// tenant with that confirmation; a refusal (409 for a tenant the platform
// needs or Flux applies) stays shown in the dialog.
export function DeleteTenantDialog({ name, open, onClose, onDeleted }: Props) {
  const submit = useSubmit();
  const confirm = async () => {
    const r = await submit.run(() =>
      apiFetch<TenantDeleted>(`/api/v1/tenants/${encodeURIComponent(name)}`, { method: "DELETE", body: { confirm: name } }),
    );
    if (r) {
      onDeleted(r);
    }
  };
  const close = () => {
    submit.clearError();
    onClose();
  };
  return (
    <ConfirmDialog
      open={open}
      title={`Supprimer le locataire « ${name} »`}
      body={
        <>
          <p>Le locataire, ses clés API et ses modèles dédiés sont supprimés. Cette action est irréversible.</p>
          {submit.error ? <ErrorBanner error={submit.error} /> : null}
        </>
      }
      confirmLabel="Supprimer définitivement"
      requireText={name}
      onConfirm={confirm}
      onClose={close}
    />
  );
}
